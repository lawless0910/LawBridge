package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/uplink"
)

// console asks the person at the terminal: questions go to out, answers
// come from in, one line each. Secrets are read with echo off when in is
// a terminal. Answers are never logged or kept.
type console struct {
	in   *bufio.Reader
	file *os.File // in, when it is a file: for echo control
	out  io.Writer

	mu      sync.Mutex
	pending chan lineResult // a read left running by a cancelled question
}

type lineResult struct {
	s   string
	err error
}

func newConsole(in io.Reader, out io.Writer) *console {
	c := &console{in: bufio.NewReader(in), out: out}
	if f, ok := in.(*os.File); ok {
		c.file = f
	}
	return c
}

// errNoAnswer means input ended before an answer came.
var errNoAnswer = errors.New("no answer (input ended)")

// ask prints prompt and reads one line, without its line ending. A secret
// is not shown as it is typed. Cancelling ctx abandons the question; the
// line being typed then goes to the next one.
func (c *console) ask(ctx context.Context, prompt string, secret bool) (string, error) {
	fmt.Fprint(c.out, prompt)
	if secret && c.file != nil {
		if restore, ok := echoOff(c.file); ok {
			defer restore()
		}
	}
	// endLine ends the prompt's line when nothing typed will: a secret is
	// not shown, not even its Enter.
	endLine := secret
	defer func() {
		if endLine {
			fmt.Fprintln(c.out)
		}
	}()
	c.mu.Lock()
	ch := c.pending
	if ch == nil {
		ch = make(chan lineResult, 1)
		c.pending = ch
		go func() {
			s, err := c.in.ReadString('\n')
			ch <- lineResult{s, err}
		}()
	}
	c.mu.Unlock()
	select {
	case r := <-ch:
		c.mu.Lock()
		c.pending = nil
		c.mu.Unlock()
		if r.err != nil {
			if !errors.Is(r.err, io.EOF) {
				return "", r.err
			}
			if r.s == "" {
				endLine = true
				return "", errNoAnswer
			}
			// A last line without a line ending still counts.
		}
		return strings.TrimRight(r.s, "\r\n"), nil
	case <-ctx.Done():
		endLine = true
		return "", ctx.Err()
	}
}

// prompter answers sshx's questions at the terminal.
type prompter struct{ c *console }

// ConfirmHostKey shows the fingerprint of an unknown host key and trusts
// it only when the person types yes (spec 7.3).
func (p prompter) ConfirmHostKey(ctx context.Context, req sshx.HostKeyRequest) (bool, error) {
	fmt.Fprintf(p.c.out, "LawBridge has not seen %s before. Its host key is\n  %s %s\n",
		req.Host, req.Key.Type(), ssh.FingerprintSHA256(req.Key))
	fmt.Fprintln(p.c.out, "Compare it with the server's key (on the server: ssh-keygen -lf /etc/ssh/ssh_host_"+
		keyFileType(req.Key.Type())+"_key.pub).")
	ans, err := p.c.ask(ctx, "Type yes to trust it and continue: ", false)
	if err != nil {
		if errors.Is(err, errNoAnswer) {
			return false, nil
		}
		return false, err
	}
	return strings.TrimSpace(ans) == "yes", nil
}

// keyFileType maps a key type to the name sshd gives its host key file.
func keyFileType(t string) string {
	switch {
	case strings.Contains(t, "ed25519"):
		return "ed25519"
	case strings.Contains(t, "ecdsa"):
		return "ecdsa"
	case strings.Contains(t, "rsa"):
		return "rsa"
	}
	return "*"
}

func (p prompter) Secret(ctx context.Context, req sshx.SecretRequest) (string, bool, error) {
	var prompt string
	switch req.Kind {
	case sshx.SecretPassphrase:
		prompt = "Passphrase for " + req.KeyFile + ": "
	default:
		prompt = req.Target.String() + "'s password: "
	}
	if req.Attempt > 1 {
		prompt = "Wrong, try again. " + prompt
	}
	s, err := p.c.ask(ctx, prompt, true)
	return answered(s, err)
}

func (p prompter) Challenge(ctx context.Context, req sshx.ChallengeRequest) ([]string, bool, error) {
	if req.Name != "" {
		fmt.Fprintln(p.c.out, req.Name)
	}
	if req.Instruction != "" {
		fmt.Fprintln(p.c.out, req.Instruction)
	}
	answers := make([]string, len(req.Questions))
	for i, q := range req.Questions {
		echo := i < len(req.Echo) && req.Echo[i]
		s, err := p.c.ask(ctx, q, !echo)
		if _, ok, err := answered(s, err); !ok || err != nil {
			return nil, ok, err
		}
		answers[i] = s
	}
	return answers, true, nil
}

// answered turns the end of input into a cancelled prompt.
func answered(s string, err error) (string, bool, error) {
	if errors.Is(err, errNoAnswer) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return s, true, nil
}

// sudoPassword asks for the sudo password of user on host, for one
// command; it is never kept.
func (c *console) sudoPassword(ctx context.Context, t sshx.Target) uplink.PasswordFunc {
	return func(retry bool) (string, bool) {
		prompt := "[sudo] password for " + t.User + " on " + t.Host + ": "
		if retry {
			prompt = "Wrong, try again. " + prompt
		}
		s, err := c.ask(ctx, prompt, true)
		if err != nil {
			return "", false
		}
		return s, true
	}
}
