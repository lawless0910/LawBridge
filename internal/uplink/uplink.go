// Package uplink runs one internet session for a server (spec sections 5
// and 6): a remote forward on the server's 127.0.0.1, the laptop's proxy
// behind it, and proxy-guard on the server, which points the server's
// tools at the forward and puts everything back when the session ends.
//
// All three share the SSH connection the caller already has open:
//
//	server tool --> 127.0.0.1:<port> on the server --(remote forward)-->
//	proxy here (allowlist, token) --> the internet
//
// The guard's exec channel carries the handshake, then a heartbeat every
// 5 seconds. Closing that channel, losing the connection or missing
// heartbeats makes the guard revert on its own.
package uplink

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	mrand "math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawBridge/guard"
	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/proxy"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"golang.org/x/crypto/ssh"
)

// Conn is what a session needs from an SSH connection; *ssh.Client (and so
// *sshx.Client) provides it.
type Conn interface {
	Listen(network, addr string) (net.Listener, error)
	NewSession() (*ssh.Session, error)
	LocalAddr() net.Addr
}

// Defaults from the spec.
const (
	DefaultHeartbeat    = 5 * time.Second
	DefaultReadyTimeout = 60 * time.Second
	DefaultStopTimeout  = 60 * time.Second
	DefaultPortTries    = 5
	PortMin, PortMax    = 20000, 60999
)

// StartCommand runs the guard on the server. -n: never ask for a password;
// a missing sudoers (doas) rule fails at once instead.
var StartCommand = GuardCommand("start")

// GuardCommand runs "proxy-guard SUB" as root without a password: through
// sudo, or doas on servers without sudo (Alpine). Wrapped in sh -c so the
// login shell may be any shell. install.sh picks the tool the same way.
func GuardCommand(sub string) string {
	return elevate("-n "+guard.Path+" "+sub, "-n "+guard.Path+" "+sub)
}

// elevate is sudo SUDOARGS, or doas DOASARGS where there is no sudo. The
// arguments must not hold single quotes.
func elevate(sudoArgs, doasArgs string) string {
	return "sh -c 'if command -v sudo >/dev/null 2>&1; then exec sudo " + sudoArgs +
		"; else exec doas " + doasArgs + "; fi'"
}

// Options configures Start. Host and Policy are required.
type Options struct {
	Host   string // as the person knows it, for the audit log
	Policy *policy.Policy
	TTL    time.Duration // clamped to 1m..24h; 0 means 8h
	Idle   time.Duration // no proxy request for this long ends the session; 0: never
	// Apply lists the guard modules (shell, apt, ...). The firewall is
	// always on.
	Apply        []string
	RestartOK    bool
	NoProxyExtra []string
	// RateLimit caps the session's bandwidth in bytes per second, both
	// ways together; 0 = no limit.
	RateLimit float64
	Audit     audit.Sink
	// OnMessage receives the guard's INFO and WARN lines. It must not block.
	OnMessage func(Message)

	// For tests.
	Command      string // default StartCommand
	Heartbeat    time.Duration
	ReadyTimeout time.Duration
	StopTimeout  time.Duration
	Resolver     proxy.Resolver
	Dial         proxy.DialFunc
	PortTries    int
	NextPort     func() int
}

// Message is an INFO or WARN line from the guard.
type Message struct {
	Kind   string // "INFO" or "WARN"
	Module string // WARN only: the module it is about
	Text   string
}

// Ready is what the guard reported once the session was set up.
type Ready struct {
	Distro  string
	Version string
	Mode    string
	Applied []string
	Skipped []Skip
	Expires time.Time
}

// Skip is a module the guard did not apply, with its reason.
type Skip struct{ Module, Reason string }

// Result says how a session ended.
type Result struct {
	// Reason: stop (asked), idle, ttl, auth_abuse, or what the guard
	// reported (no-heartbeat, eof, firewall-lost, ...), or guard_exit /
	// connection_lost when the channel closed without a word.
	Reason string
	// Reverted is the guard's verdict: "ok", "partial ..." or "" when no
	// verdict arrived (the guard then reverts on its own; check with status).
	Reverted string
}

// OK reports whether the server is known to be back to how it was.
func (r Result) OK() bool { return r.Reverted == "ok" }

// GuardError is an ERR line from the guard: the session was refused before
// anything was applied.
type GuardError struct{ Code, Text string }

func (e *GuardError) Error() string { return "guard: " + e.Code + ": " + e.Text }

// ErrNotInstalled means sudo refused to run the guard without a password:
// it is not installed, or not for this user.
var ErrNotInstalled = errors.New("proxy-guard is not installed for this user")

// ForwardError means the server refused every remote forward.
type ForwardError struct{ Err error }

func (e *ForwardError) Error() string {
	return "the server refused the port forward (AllowTcpForwarding? SELinux?): " + e.Err.Error()
}
func (e *ForwardError) Unwrap() error { return e.Err }

// Session is a running uplink.
type Session struct {
	ID    string
	Port  int
	Ready Ready

	o       Options
	sess    *ssh.Session
	stdin   io.WriteCloser
	ln      net.Listener
	proxy   *proxy.Server
	stderr  *tailBuffer
	started time.Time
	waited  chan struct{} // closed once the guard's channel has finished
	waitErr error

	wmu sync.Mutex // writes to the guard

	mu         sync.Mutex
	endReason  string // the guard's "INFO ending: <reason>"
	reverted   string
	revertedCh chan struct{} // closed on REVERTED
	eofCh      chan struct{} // closed when the guard's output ends

	stopOnce   sync.Once
	stopCh     chan struct{}
	stopReason string
	done       chan struct{}
	result     Result
}

// Start opens the forward, starts the proxy and the guard, and returns once
// the guard is READY. Cancelling ctx before that aborts and cleans up.
func Start(ctx context.Context, c Conn, o Options) (*Session, error) {
	if o.Policy == nil {
		return nil, errors.New("uplink: Policy is required")
	}
	if o.Audit == nil {
		o.Audit = audit.Discard
	}
	if o.TTL == 0 {
		o.TTL = 8 * time.Hour
	}
	o.TTL = min(max(o.TTL, time.Minute), 24*time.Hour)
	if o.Command == "" {
		o.Command = StartCommand
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = DefaultHeartbeat
	}
	if o.ReadyTimeout <= 0 {
		o.ReadyTimeout = DefaultReadyTimeout
	}
	if o.StopTimeout <= 0 {
		o.StopTimeout = DefaultStopTimeout
	}
	if o.PortTries <= 0 {
		o.PortTries = DefaultPortTries
	}
	if o.NextPort == nil {
		o.NextPort = func() int { return PortMin + mrand.IntN(PortMax-PortMin+1) }
	}
	for _, m := range o.Apply {
		if !validModule(m) {
			return nil, fmt.Errorf("uplink: unknown module %q", m)
		}
	}
	extra := strings.Join(o.NoProxyExtra, ",")
	if !validNoProxy(extra) {
		return nil, fmt.Errorf("uplink: invalid no_proxy entry in %q", extra)
	}

	s := &Session{
		ID:         newSessionID(),
		o:          o,
		stderr:     &tailBuffer{max: 4096},
		started:    time.Now(),
		revertedCh: make(chan struct{}),
		eofCh:      make(chan struct{}),
		stopCh:     make(chan struct{}),
		done:       make(chan struct{}),
	}
	token := newToken()
	ok := false
	defer func() {
		if !ok {
			s.cleanup()
		}
	}()

	// 1. The remote forward, on the server's loopback only.
	var lerr error
	for range o.PortTries {
		port := o.NextPort()
		ln, err := c.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			s.ln, s.Port = ln, port
			break
		}
		lerr = err
	}
	if s.ln == nil {
		return nil, &ForwardError{Err: lerr}
	}

	// 2. The proxy behind it.
	sink := audit.SinkFunc(func(e audit.Event) {
		e.Host, e.SessionID = o.Host, s.ID
		o.Audit.Log(e)
	})
	p, err := proxy.New(proxy.Config{
		Policy:      o.Policy,
		Token:       token,
		Resolver:    o.Resolver,
		Dial:        o.Dial,
		Audit:       sink,
		OnAuthAbuse: func() { s.requestStop("auth_abuse") },
		RateLimit:   o.RateLimit,
	})
	if err != nil {
		return nil, err
	}
	s.proxy = p
	go p.Serve(s.ln)

	// 3. The guard.
	sess, err := c.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open the guard channel: %w", err)
	}
	s.sess = sess
	if s.stdin, err = sess.StdinPipe(); err != nil {
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return nil, err
	}
	sess.Stderr = s.stderr
	if err := sess.Start(o.Command); err != nil {
		return nil, fmt.Errorf("start the guard: %w", err)
	}
	s.waited = make(chan struct{})
	go func() {
		// Wait may be called only once.
		s.waitErr = sess.Wait()
		close(s.waited)
	}()

	readyCh := make(chan Ready, 1)
	errCh := make(chan *GuardError, 1)
	go s.read(stdout, readyCh, errCh)

	hs := []string{
		"v=1",
		"session=" + s.ID,
		"port=" + strconv.Itoa(s.Port),
		"token=" + token,
		"ttl=" + strconv.Itoa(int(o.TTL/time.Second)),
		"apply=" + strings.Join(o.Apply, ","),
		"restart_ok=" + boolDigit(o.RestartOK),
		"client=" + clientIP(c.LocalAddr()),
	}
	if extra != "" {
		hs = append(hs, "no_proxy_extra="+extra)
	}
	hs = append(hs, "go")
	// A guard that already failed (sudo refused) may not read this; its
	// answer comes through the output below.
	_ = s.send(strings.Join(hs, "\n"))

	timer := time.NewTimer(o.ReadyTimeout)
	defer timer.Stop()
	select {
	case r := <-readyCh:
		s.Ready = r
	case ge := <-errCh:
		return nil, ge
	case <-s.eofCh:
		select { // READY or ERR may have raced the end of output
		case r := <-readyCh:
			s.Ready = r
		case ge := <-errCh:
			return nil, ge
		default:
			return nil, s.startFailure()
		}
	case <-timer.C:
		return nil, fmt.Errorf("the guard did not answer within %v", o.ReadyTimeout)
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	ok = true
	o.Audit.Log(audit.Event{Event: audit.SessionStart, Host: o.Host, SessionID: s.ID,
		Reason: fmt.Sprintf("applied=%s expires=%s", strings.Join(s.Ready.Applied, ","), s.Ready.Expires.UTC().Format(time.RFC3339))})
	go s.monitor()
	return s, nil
}

// startFailure explains a guard that ended without READY or ERR.
func (s *Session) startFailure() error {
	if s.waited != nil {
		s.waitExit(2 * time.Second)
	}
	msg := strings.TrimSpace(s.stderr.String())
	if containsAny(msg, sudoNRefusals) || containsAny(msg, []string{"no such file"}) {
		return fmt.Errorf("%w (%s)", ErrNotInstalled, firstLine(msg))
	}
	if msg == "" {
		return errors.New("the guard ended without an answer")
	}
	return fmt.Errorf("the guard ended without an answer: %s", firstLine(msg))
}

// waitExit waits a little for the exec channel to finish, so stderr is
// complete.
func (s *Session) waitExit(d time.Duration) {
	select {
	case <-s.waited:
	case <-time.After(d):
	}
}

// read dispatches the guard's output until it ends.
func (s *Session) read(r io.Reader, readyCh chan<- Ready, errCh chan<- *GuardError) {
	defer close(s.eofCh)
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 4096), 64<<10)
	ready := false
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		kind, rest, _ := strings.Cut(line, " ")
		switch kind {
		case "INFO":
			if reason, ok := strings.CutPrefix(rest, "ending: "); ok {
				s.mu.Lock()
				s.endReason = reason
				s.mu.Unlock()
			}
			s.message(Message{Kind: "INFO", Text: rest})
		case "WARN":
			mod, text, _ := strings.Cut(rest, " ")
			s.message(Message{Kind: "WARN", Module: mod, Text: text})
		case "READY":
			if !ready {
				ready = true
				readyCh <- parseReady(rest)
			}
		case "ERR":
			code, text, _ := strings.Cut(rest, " ")
			if !ready {
				select {
				case errCh <- &GuardError{Code: code, Text: text}:
				default:
				}
			} else {
				s.message(Message{Kind: "WARN", Module: "guard", Text: rest})
			}
		case "REVERTED":
			s.mu.Lock()
			if s.reverted == "" {
				s.reverted = rest
				close(s.revertedCh)
			}
			s.mu.Unlock()
		}
	}
}

func (s *Session) message(m Message) {
	if s.o.OnMessage != nil {
		s.o.OnMessage(m)
	}
}

func parseReady(rest string) Ready {
	var r Ready
	for _, f := range strings.Fields(rest) {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "distro":
			r.Distro = v
		case "version":
			r.Version = v
		case "mode":
			r.Mode = v
		case "applied":
			r.Applied = splitList(v)
		case "skipped":
			for _, item := range splitList(v) {
				mod, why, _ := strings.Cut(item, ":")
				r.Skipped = append(r.Skipped, Skip{Module: mod, Reason: why})
			}
		case "expires":
			if n, err := strconv.ParseInt(v, 10, 64); err == nil {
				r.Expires = time.Unix(n, 0)
			}
		}
	}
	return r
}

// monitor sends heartbeats and ends the session on stop, idle, TTL or the
// end of the guard's output.
func (s *Session) monitor() {
	hb := time.NewTicker(s.o.Heartbeat)
	defer hb.Stop()
	check := time.NewTicker(time.Second)
	defer check.Stop()
	for {
		select {
		case <-hb.C:
			_ = s.send("hb")
		case <-check.C:
			if s.o.Idle > 0 && time.Since(s.proxy.LastActivity()) >= s.o.Idle {
				s.requestStop("idle")
			}
			if !s.Ready.Expires.IsZero() && !time.Now().Before(s.Ready.Expires) {
				s.requestStop("ttl")
			}
		case <-s.stopCh:
			s.finish(s.stopReason, true)
			return
		case <-s.eofCh:
			s.mu.Lock()
			reason := s.endReason
			s.mu.Unlock()
			if reason == "" {
				reason = "connection_lost"
				s.waitExit(2 * time.Second)
				if s.exitedNormally() {
					reason = "guard_exit"
				}
			}
			s.finish(reason, false)
			return
		}
	}
}

// exitedNormally reports whether the guard's channel ended with an exit
// status, as opposed to the connection going away.
func (s *Session) exitedNormally() bool {
	select {
	case <-s.waited:
	default:
		return false
	}
	var ee *ssh.ExitError
	return s.waitErr == nil || errors.As(s.waitErr, &ee)
}

// finish asks the guard to stop (when it is still there), waits for its
// verdict, and closes everything.
func (s *Session) finish(reason string, askGuard bool) {
	if askGuard {
		if s.send("stop") == nil {
			t := time.NewTimer(s.o.StopTimeout)
			select {
			case <-s.revertedCh:
			case <-s.eofCh:
			case <-t.C:
			}
			t.Stop()
		}
	}
	s.cleanup()
	s.mu.Lock()
	s.result = Result{Reason: reason, Reverted: s.reverted}
	s.mu.Unlock()
	s.o.Audit.Log(audit.Event{Event: audit.SessionEnd, Host: s.o.Host, SessionID: s.ID,
		Reason: reason, DurationMS: time.Since(s.started).Milliseconds()})
	verdict := s.result.Reverted
	if verdict == "" {
		verdict = "unknown"
	}
	s.o.Audit.Log(audit.Event{Event: audit.RevertResult, Host: s.o.Host, SessionID: s.ID, Reason: verdict})
	close(s.done)
}

func (s *Session) cleanup() {
	if s.stdin != nil {
		s.stdin.Close()
	}
	if s.sess != nil {
		s.sess.Close()
	}
	if s.ln != nil {
		s.ln.Close()
	}
	if s.proxy != nil {
		s.proxy.Close()
	}
}

func (s *Session) send(line string) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.stdin == nil {
		return io.ErrClosedPipe
	}
	_, err := io.WriteString(s.stdin, line+"\n")
	return err
}

func (s *Session) requestStop(reason string) {
	s.stopOnce.Do(func() {
		s.stopReason = reason
		close(s.stopCh)
	})
}

// Stop ends the session: the guard reverts the server and reports back
// (up to StopTimeout). Safe to call more than once and after the session
// ended by itself.
func (s *Session) Stop() Result {
	s.requestStop("stop")
	<-s.done
	return s.Result()
}

// Done is closed once the session has ended, for whatever reason.
func (s *Session) Done() <-chan struct{} { return s.done }

// Result is how the session ended; valid once Done is closed.
func (s *Session) Result() Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.result
}

// LastActivity is when the proxy last served a request.
func (s *Session) LastActivity() time.Time { return s.proxy.LastActivity() }

// newSessionID is 16 hex characters from crypto/rand.
func newSessionID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

const tokenAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

// newToken is 32 characters of [A-Za-z0-9] from crypto/rand, without
// modulo bias.
func newToken() string {
	out := make([]byte, 0, 32)
	buf := make([]byte, 64)
	for len(out) < 32 {
		rand.Read(buf)
		for _, b := range buf {
			if b < 248 && len(out) < 32 { // 248 = 4*62
				out = append(out, tokenAlphabet[int(b)%62])
			}
		}
	}
	return string(out)
}

// clientIP is this side's address of the SSH connection, which the guard
// only logs.
func clientIP(a net.Addr) string {
	if ta, ok := a.(*net.TCPAddr); ok && ta.IP != nil {
		if v4 := ta.IP.To4(); v4 != nil {
			return v4.String()
		}
		return ta.IP.String()
	}
	return "0.0.0.0"
}

var modules = []string{"shell", "apt", "dnf", "yum", "zypper", "apk", "podman", "docker", "containerd"}

func validModule(m string) bool {
	for _, k := range modules {
		if m == k {
			return true
		}
	}
	return false
}

// validNoProxy mirrors the guard's check (spec 8.3).
func validNoProxy(s string) bool {
	if len(s) > 512 {
		return false
	}
	for _, r := range s {
		if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune(".,:/_-", r)) {
			return false
		}
	}
	return true
}

func splitList(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ",") {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

func boolDigit(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func firstLine(s string) string {
	l, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(l)
}

// tailBuffer keeps the last max bytes written to it.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

// IdleTimeout is the idle limit the session runs with (0: none).
func (s *Session) IdleTimeout() time.Duration { return s.o.Idle }
