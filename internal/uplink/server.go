package uplink

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawBridge/guard"
	"golang.org/x/crypto/ssh"
)

// GuardInfo is what Check found on a server, without sudo.
type GuardInfo struct {
	Present bool // the guard file exists
	// Allowed: sudo lets this user run "proxy-guard start" without a
	// password.
	Allowed bool
	// Problem says why the installed guard must not be used: wrong owner
	// or mode, a writable parent folder, or a different file (changed, or
	// from another LawBridge version). Empty when it is fine.
	Problem   string
	OSRelease string // /etc/os-release, for picking profiles
}

// Usable reports whether a session may start with this guard.
func (g GuardInfo) Usable() bool { return g.Present && g.Allowed && g.Problem == "" }

// checkScript runs under "sh -s", whatever the login shell is.
const checkScript = `export LC_ALL=C
g=` + guard.Path + `
echo "STAT $(stat -c '%U:%G:%a:%F' "$g" 2>/dev/null)"
for d in /usr/local/sbin /usr/local /usr; do echo "DIR $d $(stat -L -c '%U:%G:%a' "$d" 2>/dev/null)"; done
echo "SHA $(sha256sum "$g" 2>/dev/null | cut -d' ' -f1)"
[ -e ` + guard.OldPath + ` ] && echo "OLD yes"
# sudo, or doas where there is no sudo (install.sh picks the same way).
if command -v sudo >/dev/null 2>&1; then
	if sudo -n -l "$g" start >/dev/null 2>&1; then echo "SUDO yes"; else echo "SUDO no"; fi
elif command -v doas >/dev/null 2>&1 && doas -n "$g" status >/dev/null 2>&1; then
	echo "SUDO yes"
else
	echo "SUDO no"
fi
echo "OS-RELEASE"
cat /etc/os-release 2>/dev/null
`

// Check looks at the installed guard (spec 10: hash on every connect, root
// owned, mode 0755, parent folders not writable by others) and reads
// /etc/os-release.
func Check(ctx context.Context, c Conn) (GuardInfo, error) {
	out, err := run(ctx, c, "sh -s", []byte(checkScript))
	if err != nil {
		return GuardInfo{}, fmt.Errorf("check the guard: %w", err)
	}
	head, osr, _ := strings.Cut(out, "OS-RELEASE\n")
	g := GuardInfo{OSRelease: osr}
	var problems []string
	for line := range strings.Lines(head) {
		key, val, _ := strings.Cut(strings.TrimSpace(line), " ")
		val = strings.TrimSpace(val)
		switch key {
		case "STAT":
			if val == "" {
				continue
			}
			g.Present = true
			f := strings.SplitN(val, ":", 4)
			if len(f) != 4 {
				problems = append(problems, "cannot read its owner and mode")
				continue
			}
			if f[3] != "regular file" {
				problems = append(problems, guard.Path+" is not a regular file ("+f[3]+")")
			}
			if f[0] != "root" || f[1] != "root" || f[2] != "755" {
				problems = append(problems, fmt.Sprintf("%s is %s:%s mode %s, not root:root 755", guard.Path, f[0], f[1], f[2]))
			}
		case "DIR":
			dir, st, _ := strings.Cut(val, " ")
			f := strings.Split(st, ":")
			if len(f) != 3 {
				continue // a missing /usr/local/sbin shows up as a missing guard
			}
			mode, err := strconv.ParseUint(f[2], 8, 32)
			if f[0] != "root" || err != nil || mode&0o022 != 0 {
				problems = append(problems, fmt.Sprintf("folder %s is %s mode %s: others could replace the guard", dir, f[0], f[2]))
			}
		case "SHA":
			if g.Present && val != guard.SHA256() {
				if val == "" {
					problems = append(problems, "cannot read "+guard.Path)
				} else {
					problems = append(problems, "the guard on the server differs from this LawBridge version (changed, or installed by another version)")
				}
			}
		case "SUDO":
			g.Allowed = val == "yes"
		case "OLD":
			// Installing this version removes it.
			g.Present = true
			problems = append(problems, "an older version of the guard, under other names, is installed")
		}
	}
	if g.Present {
		g.Problem = strings.Join(problems, "; ")
	}
	return g, nil
}

// PasswordFunc is asked for the sudo password when sudo wants one; retry is
// true after a wrong password. Returning false cancels.
type PasswordFunc func(retry bool) (password string, ok bool)

// ErrCancelled is returned when the person declined to give the password.
var ErrCancelled = errors.New("cancelled")

// SudoError is sudo refusing: not in sudoers, wrong password three times.
type SudoError struct{ Output string }

func (e *SudoError) Error() string { return "sudo refused: " + e.Output }

// NotSudoer reports whether the user may not use sudo at all.
func (e *SudoError) NotSudoer() bool {
	return containsAny(e.Output, notSudoer)
}

// BadPassword reports whether sudo gave up after wrong passwords.
func (e *SudoError) BadPassword() bool {
	// sudo: "3 incorrect password attempts"; sudo-rs: "maximum 3 incorrect
	// authentication attempts"; doas: "Authentication failed".
	return containsAny(e.Output, []string{"incorrect password", "incorrect authentication", "authentication failed"})
}

// What sudo and sudo-rs (Ubuntu 25.10 and later) print, in lower case.
var (
	// notSudoer: the user may not run the command through sudo at all.
	notSudoer = []string{
		"not in the sudoers",     // sudo: "u is not in the sudoers file"
		"may not run",            // "Sorry, user u may not run sudo on h."
		"not allowed to",         // "Sorry, user u is not allowed to execute ..."
		"afraid i can't do that", // sudo-rs: "I'm sorry u. I'm afraid I can't do that"
		"doas: operation not permitted",
	}
	// sudoNRefusals: "sudo -n" could not run the guard without a password,
	// so the sudoers rule or the guard itself is missing.
	sudoNRefusals = append([]string{
		"password is required",                   // sudo
		"interactive authentication is required", // sudo-rs
		"authentication required",                // doas -n
		"operation not permitted",                // doas: no rule
		"command not found",
	}, notSudoer...)
)

// containsAny reports whether s, in lower case, contains one of keys.
func containsAny(s string, keys []string) bool {
	low := strings.ToLower(s)
	for _, k := range keys {
		if strings.Contains(low, k) {
			return true
		}
	}
	return false
}

// ScriptError is install.sh or uninstall.sh reporting a failure.
type ScriptError struct{ Text string }

func (e *ScriptError) Error() string { return e.Text }

var userRE = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}\$?$`)

// Install puts the guard, the sudoers rule and the boot sweep unit on the
// server (spec 8.1), for user. It needs full sudo once: password is asked
// if sudo wants one.
func Install(ctx context.Context, c Conn, user string, password PasswordFunc) error {
	if !userRE.MatchString(user) {
		return fmt.Errorf("user name %q cannot be used in a sudoers rule", user)
	}
	return withStage(ctx, c, map[string][]byte{
		"proxy-guard":         guard.Script(),
		"proxy-sweep.service": guard.SweepUnit(),
		"install.sh":          guard.InstallScript(),
	}, func(stage string) error {
		return runSudo(ctx, c, "sh "+stage+"/install.sh "+stage+" "+user+" "+guard.SHA256(),
			"PROXY-INSTALL-OK", "PROXY-INSTALL-ERR", password)
	})
}

// Uninstall sweeps and removes everything Install put on the server.
func Uninstall(ctx context.Context, c Conn, password PasswordFunc) error {
	return withStage(ctx, c, map[string][]byte{"uninstall.sh": guard.UninstallScript()}, func(stage string) error {
		return runSudo(ctx, c, "sh "+stage+"/uninstall.sh", "PROXY-UNINSTALL-OK", "PROXY-UNINSTALL-ERR", password)
	})
}

var stageRE = regexp.MustCompile(`^/tmp/proxy\.[A-Za-z0-9]{8,}$`)

// withStage uploads files to a fresh private folder in /tmp, runs f, and
// removes the folder. /tmp rather than $HOME: root may not read a home
// folder on NFS.
func withStage(ctx context.Context, c Conn, files map[string][]byte, f func(stage string) error) error {
	out, err := run(ctx, c, "mktemp -d /tmp/proxy.XXXXXXXX", nil)
	if err != nil {
		return fmt.Errorf("make a staging folder: %w", err)
	}
	stage := strings.TrimSpace(out)
	if !stageRE.MatchString(stage) {
		return fmt.Errorf("unexpected staging folder %q", stage)
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		_, _ = run(cctx, c, "rm -rf "+stage, nil)
	}()
	for name, b := range files {
		if _, err := run(ctx, c, "cat > "+stage+"/"+name, b); err != nil {
			return fmt.Errorf("upload %s: %w", name, err)
		}
	}
	return f(stage)
}

// doasPromptRE is the password prompt of doas, which cannot be told to
// print another: "doas (user@host) password: ".
var doasPromptRE = regexp.MustCompile(`doas \([^)\s]*\) password: `)

// SudoPrompt is the prompt sudo is told to print, so the app knows when to
// send the password. Plain characters only: it passes through the login
// shell unquoted.
const SudoPrompt = "PROXY_SUDO_PASSWORD:"

// runSudo runs "sudo cmd" in a PTY (some sudoers require a tty), answers
// password prompts, and waits for okMark or errMark in the output.
func runSudo(ctx context.Context, c Conn, cmd, okMark, errMark string, password PasswordFunc) error {
	sess, err := c.NewSession()
	if err != nil {
		return err
	}
	defer sess.Close()
	modes := ssh.TerminalModes{ssh.ECHO: 0, ssh.TTY_OP_ISPEED: 38400, ssh.TTY_OP_OSPEED: 38400}
	if err := sess.RequestPty("dumb", 24, 200, modes); err != nil {
		return fmt.Errorf("request a terminal for sudo: %w", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return err
	}
	if err := sess.Start(elevate("-p "+SudoPrompt+" "+cmd, cmd)); err != nil {
		return err
	}
	chunks := make(chan []byte, 16)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := stdout.Read(buf)
			if n > 0 {
				chunks <- bytes.Clone(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	var out []byte
	asked := 0
	for {
		select {
		case b, ok := <-chunks:
			if !ok {
				return outcome(string(out), okMark, errMark, true)
			}
			out = append(out, b...)
			if len(out) > 64<<10 {
				out = out[len(out)-(64<<10):]
			}
			text := string(out)
			if n := strings.Count(text, SudoPrompt) + len(doasPromptRE.FindAllString(text, -1)); n > asked {
				asked = n
				pw, ok := password(asked > 1)
				if !ok {
					return ErrCancelled
				}
				_, _ = io.WriteString(stdin, pw+"\n")
			}
			if err := outcome(text, okMark, errMark, false); err != errPending {
				drain(chunks, 5*time.Second) // let the script finish before closing
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

var errPending = errors.New("pending")

// drain reads what is left of the output until it ends or d passes.
func drain(chunks <-chan []byte, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		select {
		case _, ok := <-chunks:
			if !ok {
				return
			}
		case <-t.C:
			return
		}
	}
}

// outcome reads the result marks from a script's output; ended says the
// output is complete.
func outcome(text, okMark, errMark string, ended bool) error {
	if i := strings.Index(text, errMark); i >= 0 {
		rest := text[i+len(errMark):]
		if j := strings.IndexAny(rest, "\r\n"); j >= 0 {
			rest = rest[:j]
		} else if !ended {
			return errPending // wait for the whole line
		}
		return &ScriptError{Text: strings.TrimSpace(rest)}
	}
	if strings.Contains(text, okMark) {
		return nil
	}
	if !ended {
		return errPending
	}
	clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(text, SudoPrompt, ""), "\r", ""))
	return &SudoError{Output: lastLines(clean, 3)}
}

func lastLines(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.TrimSpace(strings.Join(lines, " "))
}

// Status is what "proxy-guard status" reports.
type Status struct {
	Session   string   // the running session's line, "" when none
	Leftovers []string // what an earlier session left behind
	Clean     bool
}

// GuardStatus asks the guard whether a session runs and what is left over.
func GuardStatus(ctx context.Context, c Conn) (Status, error) {
	out, err := run(ctx, c, GuardCommand("status"), nil)
	if err != nil {
		return Status{}, sudoNError(err)
	}
	var st Status
	for line := range strings.Lines(out) {
		key, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "SESSION":
			if rest != "none" {
				st.Session = rest
			}
		case "LEFTOVER":
			st.Leftovers = append(st.Leftovers, rest)
		case "CLEAN":
			st.Clean = rest == "yes"
		}
	}
	return st, nil
}

// Sweep reverts whatever earlier sessions left on the server. It refuses
// while a session runs.
func Sweep(ctx context.Context, c Conn) error {
	out, err := run(ctx, c, GuardCommand("sweep"), nil)
	if strings.Contains(out, "SWEPT ok") {
		return nil
	}
	for line := range strings.Lines(out) {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "ERR "); ok {
			code, text, _ := strings.Cut(rest, " ")
			return &GuardError{Code: code, Text: text}
		}
	}
	if err != nil {
		return sudoNError(err)
	}
	return fmt.Errorf("unexpected answer from the guard: %q", lastLines(out, 2))
}

// sudoNError turns "sudo -n" refusing into ErrNotInstalled.
func sudoNError(err error) error {
	var re *runError
	if errors.As(err, &re) {
		if containsAny(re.stderr, sudoNRefusals) {
			return fmt.Errorf("%w (%s)", ErrNotInstalled, firstLine(re.stderr))
		}
	}
	return err
}

// runError is a command that exited non-zero.
type runError struct {
	cmd    string
	err    error
	stderr string
}

func (e *runError) Error() string {
	if e.stderr != "" {
		return fmt.Sprintf("%s: %v: %s", e.cmd, e.err, firstLine(e.stderr))
	}
	return fmt.Sprintf("%s: %v", e.cmd, e.err)
}

func (e *runError) Unwrap() error { return e.err }

// run runs cmd without a PTY, feeding stdin, and returns its output.
func run(ctx context.Context, c Conn, cmd string, stdin []byte) (string, error) {
	sess, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	sess.Stdin = bytes.NewReader(stdin)
	out := &capBuffer{max: 256 << 10}
	errb := &capBuffer{max: 16 << 10}
	sess.Stdout, sess.Stderr = out, errb
	done := make(chan error, 1)
	go func() { done <- sess.Run(cmd) }()
	select {
	case err := <-done:
		if err != nil {
			return out.String(), &runError{cmd: strings.Fields(cmd)[0], err: err, stderr: strings.TrimSpace(errb.String())}
		}
		return out.String(), nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// capBuffer keeps the first max bytes written to it.
type capBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (c *capBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if room := c.max - len(c.b); room > 0 {
		c.b = append(c.b, p[:min(len(p), room)]...)
	}
	return len(p), nil
}

func (c *capBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.b)
}
