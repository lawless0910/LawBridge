package sshx

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Prompter asks the person at the keyboard. Every method blocks until the
// person answers or ctx is done. ok=false means the person cancelled.
// Implementations must never log or persist the answers.
type Prompter interface {
	// ConfirmHostKey is called for a host that is not in any known_hosts
	// file. Returning true trusts the key and records it.
	ConfirmHostKey(ctx context.Context, req HostKeyRequest) (ok bool, err error)
	// Secret asks for a password or a key passphrase.
	Secret(ctx context.Context, req SecretRequest) (secret string, ok bool, err error)
	// Challenge answers a keyboard-interactive round.
	Challenge(ctx context.Context, req ChallengeRequest) (answers []string, ok bool, err error)
}

// HostKeyRequest describes an unknown host key.
type HostKeyRequest struct {
	Host string // host or [host]:port, as written to known_hosts
	Key  ssh.PublicKey
}

// SecretKind tells a Prompter what is being asked for.
type SecretKind int

// Secret kinds.
const (
	SecretPassword SecretKind = iota
	SecretPassphrase
)

// SecretRequest describes a password or passphrase prompt.
type SecretRequest struct {
	Kind    SecretKind
	Target  Target
	KeyFile string // for SecretPassphrase
	Attempt int    // 1 for the first try
}

// ChallengeRequest is one keyboard-interactive round from the server.
type ChallengeRequest struct {
	Target      Target
	Name        string
	Instruction string
	Questions   []string
	Echo        []bool
	Attempt     int
}

// ErrCancelled is returned when the person cancels a prompt.
var ErrCancelled = errors.New("cancelled by user")

// ErrHostKeyRejected is returned when the person does not trust an unknown
// host key.
var ErrHostKeyRejected = errors.New("host key not trusted")

// HostKeyChangedError means the server presented a key that differs from
// the one recorded in known_hosts: possibly a man-in-the-middle attack.
// There is deliberately no way to bypass it (spec 7.3, checklist item 1).
type HostKeyChangedError struct {
	Host        string
	KeyType     string
	Fingerprint string
	KnownIn     []string // "file:line" of the recorded keys
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("host key for %s changed: server presented %s %s, known keys at %s",
		e.Host, e.KeyType, e.Fingerprint, strings.Join(e.KnownIn, ", "))
}

// AuthError means the server rejected every authentication method tried.
type AuthError struct {
	Err error
}

func (e *AuthError) Error() string { return "authentication failed: " + e.Err.Error() }
func (e *AuthError) Unwrap() error { return e.Err }

// KeyFileError means an identity file could not be used.
type KeyFileError struct {
	Path string
	Err  error
}

func (e *KeyFileError) Error() string { return fmt.Sprintf("key file %s: %v", e.Path, e.Err) }
func (e *KeyFileError) Unwrap() error { return e.Err }

// ErrPuTTYKey is returned for PuTTY .ppk files, which are not supported.
var ErrPuTTYKey = errors.New("PuTTY .ppk keys are not supported; export the key in OpenSSH format with PuTTYgen")
