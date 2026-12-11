package sshx

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// AuthOptions selects authentication methods. The zero value tries nothing
// but explicit key files; callers opt in to the agent, default keys and
// passwords. Tests rely on this so they never touch a real agent or ~/.ssh.
type AuthOptions struct {
	// KeyFiles are identity files tried first, in order.
	KeyFiles []string
	// DefaultKeyDir, when set and KeyFiles is empty, makes id_ed25519,
	// id_ecdsa and id_rsa in that directory candidates (like OpenSSH).
	DefaultKeyDir string
	// UseAgent tries keys from ssh-agent (SSH_AUTH_SOCK, or the Windows
	// OpenSSH agent pipe).
	UseAgent bool
	// AgentPath overrides where the agent is reached (tests).
	AgentPath string
	// AllowPassword enables keyboard-interactive and password prompts.
	// Answers are kept in memory only for the login.
	AllowPassword bool
}

// maxPasswordTries bounds password / keyboard-interactive retries.
const maxPasswordTries = 3

var defaultKeyNames = []string{"id_ed25519", "id_ecdsa", "id_rsa"}

// authMethods builds the auth methods for one login. cleanup closes the
// agent connection and must be called after the handshake.
func authMethods(ctx context.Context, o AuthOptions, t Target, p Prompter) (methods []ssh.AuthMethod, cleanup func()) {
	var closers []io.Closer
	cleanup = func() {
		for _, c := range closers {
			c.Close()
		}
	}

	methods = append(methods, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
		var signers []ssh.Signer
		seen := map[string]bool{}
		addSigner := func(s ssh.Signer) {
			fp := ssh.FingerprintSHA256(s.PublicKey())
			if !seen[fp] {
				seen[fp] = true
				signers = append(signers, s)
			}
		}
		for _, path := range o.KeyFiles {
			s, err := loadKeyFile(ctx, path, t, p, true)
			if err != nil {
				return nil, err
			}
			if s != nil {
				addSigner(s)
			}
		}
		if o.UseAgent {
			if conn, err := dialAgent(o.AgentPath); err == nil {
				closers = append(closers, conn)
				if ss, err := agent.NewClient(conn).Signers(); err == nil {
					for _, s := range ss {
						addSigner(s)
					}
				}
			}
		}
		if len(o.KeyFiles) == 0 && o.DefaultKeyDir != "" {
			for _, name := range defaultKeyNames {
				path := filepath.Join(o.DefaultKeyDir, name)
				if _, err := os.Stat(path); err != nil {
					continue
				}
				// Default keys are best effort: an unusable one is skipped.
				if s, err := loadKeyFile(ctx, path, t, p, false); err == nil && s != nil {
					addSigner(s)
				}
			}
		}
		return signers, nil
	}))

	if o.AllowPassword && p != nil {
		kbdAttempt := 0
		methods = append(methods, ssh.RetryableAuthMethod(ssh.KeyboardInteractive(
			func(name, instruction string, questions []string, echos []bool) ([]string, error) {
				if len(questions) == 0 {
					return nil, nil // informational round
				}
				kbdAttempt++
				answers, ok, err := p.Challenge(ctx, ChallengeRequest{
					Target: t, Name: name, Instruction: instruction,
					Questions: questions, Echo: echos, Attempt: kbdAttempt,
				})
				if err != nil {
					return nil, err
				}
				if !ok {
					return nil, ErrCancelled
				}
				return answers, nil
			}), maxPasswordTries))

		pwAttempt := 0
		methods = append(methods, ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
			pwAttempt++
			secret, ok, err := p.Secret(ctx, SecretRequest{Kind: SecretPassword, Target: t, Attempt: pwAttempt})
			if err != nil {
				return "", err
			}
			if !ok {
				return "", ErrCancelled
			}
			return secret, nil
		}), maxPasswordTries))
	}
	return methods, cleanup
}

// checkKeyFile verifies that an identity file exists and is a supported
// private key, without asking for its passphrase. Dial runs it up front so a
// bad -i file is reported even when the server never asks for a public key.
func checkKeyFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return &KeyFileError{Path: path, Err: err}
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("PuTTY-User-Key-File-")) {
		return &KeyFileError{Path: path, Err: ErrPuTTYKey}
	}
	_, err = ssh.ParseRawPrivateKey(data)
	var missing *ssh.PassphraseMissingError
	if err != nil && !errors.As(err, &missing) {
		return &KeyFileError{Path: path, Err: err}
	}
	return nil
}

// loadKeyFile parses an identity file, asking for the passphrase when the
// key is encrypted. A nil signer with nil error means the person cancelled
// the passphrase prompt; the key is skipped. With strict=false, problems
// are reported as errors the caller may ignore.
func loadKeyFile(ctx context.Context, path string, t Target, p Prompter, strict bool) (ssh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &KeyFileError{Path: path, Err: err}
	}
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("PuTTY-User-Key-File-")) {
		return nil, &KeyFileError{Path: path, Err: ErrPuTTYKey}
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err == nil {
		return signer, nil
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		return nil, &KeyFileError{Path: path, Err: err}
	}
	if p == nil {
		return nil, &KeyFileError{Path: path, Err: errors.New("key is encrypted and no prompt is available")}
	}
	for attempt := 1; attempt <= maxPasswordTries; attempt++ {
		pass, ok, err := p.Secret(ctx, SecretRequest{Kind: SecretPassphrase, Target: t, KeyFile: path, Attempt: attempt})
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, nil
		}
		signer, err := ssh.ParsePrivateKeyWithPassphrase(data, []byte(pass))
		if err == nil {
			return signer, nil
		}
		if !errors.Is(err, x509.IncorrectPasswordError) {
			return nil, &KeyFileError{Path: path, Err: err}
		}
	}
	if strict {
		return nil, &KeyFileError{Path: path, Err: errors.New("wrong passphrase")}
	}
	return nil, nil
}

// isAuthFailure reports whether a handshake error means every auth method
// was rejected.
func isAuthFailure(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unable to authenticate")
}
