package sshx

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// HostKeys verifies server host keys against known_hosts files (spec 7.3).
// New hosts are appended to Path only; Extra files (for example the user's
// ~/.ssh/known_hosts) are read but never modified.
type HostKeys struct {
	Path  string
	Extra []string

	mu sync.Mutex // serializes appends to Path
}

// NewHostKeys returns a verifier writing to path and also consulting the
// read-only extra files that exist.
func NewHostKeys(path string, extra ...string) *HostKeys {
	return &HostKeys{Path: path, Extra: extra}
}

func (h *HostKeys) files() ([]string, error) {
	if err := os.MkdirAll(filepath.Dir(h.Path), 0o700); err != nil {
		return nil, fmt.Errorf("known_hosts: %w", err)
	}
	f, err := os.OpenFile(h.Path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("known_hosts: %w", err)
	}
	f.Close()
	files := []string{h.Path}
	for _, x := range h.Extra {
		if x == "" || x == h.Path {
			continue
		}
		if st, err := os.Stat(x); err == nil && st.Mode().IsRegular() {
			files = append(files, x)
		}
	}
	return files, nil
}

func (h *HostKeys) db() (ssh.HostKeyCallback, error) {
	files, err := h.files()
	if err != nil {
		return nil, err
	}
	cb, err := knownhosts.New(files...)
	if err != nil {
		return nil, fmt.Errorf("known_hosts: %w", err)
	}
	return cb, nil
}

// Callback returns a HostKeyCallback that accepts recorded keys, refuses
// changed or revoked keys, and asks p about unknown hosts, recording the
// key when the person trusts it. A nil p refuses unknown hosts.
func (h *HostKeys) Callback(ctx context.Context, p Prompter) (ssh.HostKeyCallback, error) {
	check, err := h.db()
	if err != nil {
		return nil, err
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		if err == nil {
			return nil
		}
		var ke *knownhosts.KeyError
		if !errors.As(err, &ke) {
			return err // revoked key, unreadable file, ...
		}
		if len(ke.Want) > 0 {
			ce := &HostKeyChangedError{
				Host:        knownhosts.Normalize(hostname),
				KeyType:     key.Type(),
				Fingerprint: ssh.FingerprintSHA256(key),
			}
			for _, w := range ke.Want {
				ce.KnownIn = append(ce.KnownIn, fmt.Sprintf("%s:%d", w.Filename, w.Line))
			}
			return ce
		}
		if p == nil {
			return ErrHostKeyRejected
		}
		ok, err := p.ConfirmHostKey(ctx, HostKeyRequest{Host: knownhosts.Normalize(hostname), Key: key})
		if err != nil {
			return err
		}
		if !ok {
			return ErrHostKeyRejected
		}
		return h.add(hostname, key)
	}, nil
}

func (h *HostKeys) add(hostname string, key ssh.PublicKey) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	f, err := os.OpenFile(h.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("known_hosts: %w", err)
	}
	line := knownhosts.Line([]string{hostname}, key) + "\n"
	if _, err := f.WriteString(line); err != nil {
		f.Close()
		return fmt.Errorf("known_hosts: %w", err)
	}
	return f.Close()
}

// probeKey is a fixed public key that no real host uses; checking it makes
// knownhosts report which keys it does know for a host.
var probeKey = func() ssh.PublicKey {
	pub := ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)).Public()
	k, err := ssh.NewPublicKey(pub)
	if err != nil {
		panic(err)
	}
	return k
}()

// Algorithms returns the host key algorithms to offer when connecting to
// addr: those matching keys already recorded for it first, then the usual
// defaults. Without this, a server with several host keys could negotiate a
// key type we have not recorded and be reported as changed. It returns nil
// (use library defaults) for unknown hosts.
func (h *HostKeys) Algorithms(addr string) []string {
	check, err := h.db()
	if err != nil {
		return nil
	}
	err = check(addr, &net.TCPAddr{IP: net.IPv4zero}, probeKey)
	var ke *knownhosts.KeyError
	if !errors.As(err, &ke) || len(ke.Want) == 0 {
		return nil
	}
	var algos []string
	for _, w := range ke.Want {
		for _, a := range algorithmsForKeyType(w.Key.Type()) {
			if !slices.Contains(algos, a) {
				algos = append(algos, a)
			}
		}
	}
	for _, a := range ssh.SupportedAlgorithms().HostKeys {
		if !slices.Contains(algos, a) {
			algos = append(algos, a)
		}
	}
	return algos
}

func algorithmsForKeyType(t string) []string {
	if t == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{t}
}
