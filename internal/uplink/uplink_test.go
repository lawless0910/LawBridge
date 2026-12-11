package uplink

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"github.com/lawless0910/LawBridge/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// fakeGuard plays lawbridge-guard on the test server.
type fakeGuard struct {
	err      string // answer "ERR <err>" instead of READY
	sudoFail string // what sudo prints when it refuses, as when the guard is not installed
	silent   bool   // never answer
	vanish   bool   // exit right after READY, without reverting
	expires  int64  // READY expires=; 0: now + ttl
	// probe runs before READY, against the forwarded port.
	probe func(port int, token string) error

	mu   sync.Mutex
	hs   map[string]string
	hbs  int
	eof  bool
	stop bool
}

func (g *fakeGuard) exec(e *sshtest.Exec) uint32 {
	if e.Command != StartCommand {
		fmt.Fprintf(e.Stderr, "unexpected command %q\n", e.Command)
		return 127
	}
	if g.sudoFail != "" {
		fmt.Fprintln(e.Stderr, g.sudoFail)
		return 1
	}
	br := bufio.NewReader(e.Stdin)
	hs := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return 1
		}
		line = strings.TrimSuffix(line, "\n")
		if line == "go" {
			break
		}
		k, v, _ := strings.Cut(line, "=")
		hs[k] = v
	}
	g.mu.Lock()
	g.hs = hs
	g.mu.Unlock()
	if g.silent {
		io.Copy(io.Discard, br)
		return 0
	}
	if g.err != "" {
		fmt.Fprintf(e.Stdout, "ERR %s\n", g.err)
		return 1
	}
	fmt.Fprint(e.Stdout, "INFO sweeping leftovers of an earlier session\n")
	fmt.Fprint(e.Stdout, "WARN apt apt without sudo cannot read the settings\n")
	if g.probe != nil {
		port, _ := strconv.Atoi(hs["port"])
		if err := g.probe(port, hs["token"]); err != nil {
			fmt.Fprintf(e.Stdout, "ERR probe %v\n", err)
			return 1
		}
	}
	exp := g.expires
	if exp == 0 {
		ttl, _ := strconv.Atoi(hs["ttl"])
		exp = time.Now().Unix() + int64(ttl)
	}
	fmt.Fprintf(e.Stdout, "READY distro=ubuntu version=24.04 mode=systemd applied=firewall,shell,apt skipped=podman:not-supported-yet,dnf:not-found expires=%d\n", exp)
	if g.vanish {
		return 1
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			g.mu.Lock()
			g.eof = true
			g.mu.Unlock()
			return 0
		}
		switch strings.TrimSpace(line) {
		case "hb":
			g.mu.Lock()
			g.hbs++
			g.mu.Unlock()
		case "stop":
			g.mu.Lock()
			g.stop = true
			g.mu.Unlock()
			fmt.Fprint(e.Stdout, "INFO ending: stop\nREVERTED ok\n")
			return 0
		}
	}
}

func (g *fakeGuard) handshake() map[string]string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hs
}

func (g *fakeGuard) heartbeats() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.hbs
}

type env struct {
	srv      *sshtest.Server
	client   *ssh.Client
	guard    *fakeGuard
	upstream int // port of an echo server reachable as upstream.test
	audit    *auditLog
}

type auditLog struct {
	mu  sync.Mutex
	evs []audit.Event
}

func (a *auditLog) Log(e audit.Event) {
	a.mu.Lock()
	a.evs = append(a.evs, e)
	a.mu.Unlock()
}

func (a *auditLog) events() []audit.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]audit.Event(nil), a.evs...)
}

func (a *auditLog) kinds() []string {
	var out []string
	for _, e := range a.events() {
		out = append(out, e.Event)
	}
	return out
}

func setup(t *testing.T, g *fakeGuard, refuse func(int) bool) *env {
	t.Helper()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: g.exec, RefuseForward: refuse})
	client, err := ssh.Dial("tcp", srv.Addr, &ssh.ClientConfig{
		User:            "tester",
		Auth:            []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeys[0].PublicKey()),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return &env{srv: srv, client: client, guard: g, upstream: echoServer(t), audit: &auditLog{}}
}

// echoServer stands in for an internet host.
func echoServer(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

type fakeResolver map[string]netip.Addr

func (r fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := r[host]; ok {
		return []netip.Addr{a}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// freePort finds a port the test server can bind.
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func (e *env) options(t *testing.T) Options {
	pol, err := policy.New([]policy.Rule{{Pattern: "upstream.test", Ports: []int{e.upstream}}}, []string{"127.0.0.1/32"})
	if err != nil {
		t.Fatal(err)
	}
	return Options{
		Host:         "lab",
		Policy:       pol,
		TTL:          time.Hour,
		Apply:        []string{"shell", "apt"},
		Audit:        e.audit,
		Heartbeat:    20 * time.Millisecond,
		ReadyTimeout: 5 * time.Second,
		StopTimeout:  5 * time.Second,
		Resolver:     fakeResolver{"upstream.test": netip.MustParseAddr("127.0.0.1")},
		NextPort:     func() int { return freePort(t) },
	}
}

// connectThrough opens a CONNECT tunnel through the forwarded port, as a
// tool on the server would, and checks an echo through it.
func connectThrough(port int, token string, upstream int) error {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	auth := base64.StdEncoding.EncodeToString([]byte("lawbridge:" + token))
	fmt.Fprintf(c, "CONNECT upstream.test:%d HTTP/1.1\r\nHost: upstream.test:%d\r\nProxy-Authorization: Basic %s\r\n\r\n", upstream, upstream, auth)
	br := bufio.NewReader(c)
	status, err := br.ReadString('\n')
	if err != nil {
		return err
	}
	if !strings.Contains(status, " 200 ") {
		return fmt.Errorf("proxy said %q", strings.TrimSpace(status))
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if l == "\r\n" {
			break
		}
	}
	fmt.Fprint(c, "ping\n")
	got, err := br.ReadString('\n')
	if err != nil || got != "ping\n" {
		return fmt.Errorf("echo = %q, %v", got, err)
	}
	return nil
}

func TestStartTunnelHeartbeatStop(t *testing.T) {
	g := &fakeGuard{}
	e := setup(t, g, nil)
	g.probe = func(port int, token string) error { return connectThrough(port, token, e.upstream) }

	var mu sync.Mutex
	var msgs []Message
	o := e.options(t)
	o.OnMessage = func(m Message) {
		mu.Lock()
		msgs = append(msgs, m)
		mu.Unlock()
	}
	s, err := Start(context.Background(), e.client, o)
	if err != nil {
		t.Fatal(err)
	}

	hs := g.handshake()
	checks := map[string]string{
		"v":          `^1$`,
		"session":    `^[0-9a-f]{16}$`,
		"port":       `^` + strconv.Itoa(s.Port) + `$`,
		"token":      `^[A-Za-z0-9]{32}$`,
		"ttl":        `^3600$`,
		"apply":      `^shell,apt$`,
		"restart_ok": `^0$`,
		"client":     `^127\.0\.0\.1$`,
	}
	for k, re := range checks {
		if !regexp.MustCompile(re).MatchString(hs[k]) {
			t.Errorf("handshake %s=%q, want %s", k, hs[k], re)
		}
	}
	if len(hs) != len(checks) {
		t.Errorf("handshake has extra keys: %v", hs)
	}
	if hs["session"] != s.ID {
		t.Errorf("session id %q, handshake %q", s.ID, hs["session"])
	}
	e.srv.WaitEvent(t, fmt.Sprintf("forward 127.0.0.1:%d", s.Port))

	r := s.Ready
	if r.Distro != "ubuntu" || r.Version != "24.04" || r.Mode != "systemd" ||
		strings.Join(r.Applied, ",") != "firewall,shell,apt" || len(r.Skipped) != 2 ||
		r.Skipped[0] != (Skip{"podman", "not-supported-yet"}) || time.Until(r.Expires) < 59*time.Minute {
		t.Errorf("Ready = %+v", r)
	}
	mu.Lock()
	if len(msgs) != 2 || msgs[0].Kind != "INFO" || msgs[1] != (Message{"WARN", "apt", "apt without sudo cannot read the settings"}) {
		t.Errorf("messages = %+v", msgs)
	}
	mu.Unlock()

	// Tools on the server keep working while the session runs.
	if err := connectThrough(s.Port, hs["token"], e.upstream); err != nil {
		t.Fatal(err)
	}
	// A wrong token is refused.
	if err := connectThrough(s.Port, strings.Repeat("x", 32), e.upstream); err == nil || !strings.Contains(err.Error(), "407") {
		t.Errorf("wrong token: %v", err)
	}
	waitFor(t, "heartbeats", func() bool { return g.heartbeats() >= 2 })

	res := s.Stop()
	if res != (Result{Reason: "stop", Reverted: "ok"}) || !res.OK() {
		t.Errorf("Stop = %+v", res)
	}
	if s.Stop() != res {
		t.Error("a second Stop gave another result")
	}
	select {
	case <-s.Done():
	default:
		t.Error("Done not closed after Stop")
	}
	e.srv.WaitEvent(t, fmt.Sprintf("forward closed 127.0.0.1:%d", s.Port))
	if err := connectThrough(s.Port, hs["token"], e.upstream); err == nil {
		t.Error("the forward still works after Stop")
	}

	kinds := strings.Join(e.audit.kinds(), " ")
	for _, k := range []string{"session_start", "request", "auth_fail"} {
		if !strings.Contains(kinds, k) {
			t.Errorf("no %s in audit log: %s", k, kinds)
		}
	}
	if !strings.HasSuffix(kinds, "session_end revert_result") {
		t.Errorf("audit log does not end with session_end revert_result: %s", kinds)
	}
	for _, ev := range e.audit.events() {
		if ev.SessionID != s.ID || ev.Host != "lab" {
			t.Errorf("audit event without session/host: %+v", ev)
		}
		if strings.Contains(fmt.Sprintf("%+v", ev), hs["token"]) {
			t.Errorf("token in audit event: %+v", ev)
		}
	}
	last := e.audit.events()[len(e.audit.events())-1]
	if last.Event != audit.RevertResult || last.Reason != "ok" {
		t.Errorf("last audit event = %+v", last)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func waitDone(t *testing.T, s *Session) Result {
	t.Helper()
	select {
	case <-s.Done():
		return s.Result()
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end")
		return Result{}
	}
}

func TestForwardRetriesOtherPorts(t *testing.T) {
	refused := 0
	var mu sync.Mutex
	e := setup(t, &fakeGuard{}, func(int) bool {
		mu.Lock()
		defer mu.Unlock()
		refused++
		return refused <= 2
	})
	s, err := Start(context.Background(), e.client, e.options(t))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if refused != 3 {
		t.Errorf("tries = %d, want 3", refused)
	}
}

func TestForwardRefused(t *testing.T) {
	e := setup(t, &fakeGuard{}, func(int) bool { return true })
	_, err := Start(context.Background(), e.client, e.options(t))
	var fe *ForwardError
	if !errors.As(err, &fe) {
		t.Fatalf("err = %v, want ForwardError", err)
	}
	if n := strings.Count(strings.Join(e.srv.Events(), "\n"), "forward refused"); n != DefaultPortTries {
		t.Errorf("tried %d ports, want %d", n, DefaultPortTries)
	}
}

func TestGuardRefuses(t *testing.T) {
	e := setup(t, &fakeGuard{err: "busy session=0123456789abcdef user=bob since=1"}, nil)
	_, err := Start(context.Background(), e.client, e.options(t))
	var ge *GuardError
	if !errors.As(err, &ge) || ge.Code != "busy" || !strings.Contains(ge.Text, "user=bob") {
		t.Fatalf("err = %v", err)
	}
	e.srv.WaitEvent(t, "forward closed")
}

func TestGuardNotInstalled(t *testing.T) {
	for _, msg := range []string{
		"sudo: a password is required",
		"sudo: interactive authentication is required", // sudo-rs
		"sudo: /usr/local/sbin/lawbridge-guard: command not found",
		"sudo: '/usr/local/sbin/lawbridge-guard': command not found", // sudo-rs
		"Sorry, user tester is not allowed to execute '/usr/local/sbin/lawbridge-guard start' as root on h.",
		"sudo: I'm sorry tester. I'm afraid I can't do that", // sudo-rs
	} {
		t.Run(msg, func(t *testing.T) {
			e := setup(t, &fakeGuard{sudoFail: msg}, nil)
			_, err := Start(context.Background(), e.client, e.options(t))
			if !errors.Is(err, ErrNotInstalled) {
				t.Fatalf("err = %v, want ErrNotInstalled", err)
			}
			e.srv.WaitEvent(t, "forward closed")
		})
	}
}

func TestGuardSilent(t *testing.T) {
	e := setup(t, &fakeGuard{silent: true}, nil)
	o := e.options(t)
	o.ReadyTimeout = 200 * time.Millisecond
	_, err := Start(context.Background(), e.client, o)
	if err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("err = %v", err)
	}
}

func TestCancelBeforeReady(t *testing.T) {
	e := setup(t, &fakeGuard{silent: true}, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	_, err := Start(ctx, e.client, e.options(t))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestGuardVanishes(t *testing.T) {
	e := setup(t, &fakeGuard{vanish: true}, nil)
	s, err := Start(context.Background(), e.client, e.options(t))
	if err != nil {
		t.Fatal(err)
	}
	if r := waitDone(t, s); r.Reason != "guard_exit" || r.Reverted != "" || r.OK() {
		t.Errorf("result = %+v", r)
	}
}

func TestConnectionLost(t *testing.T) {
	e := setup(t, &fakeGuard{}, nil)
	s, err := Start(context.Background(), e.client, e.options(t))
	if err != nil {
		t.Fatal(err)
	}
	e.srv.DropConnections()
	if r := waitDone(t, s); r.Reason != "connection_lost" || r.OK() {
		t.Errorf("result = %+v", r)
	}
}

func TestIdleTimeout(t *testing.T) {
	g := &fakeGuard{}
	e := setup(t, g, nil)
	o := e.options(t)
	o.Idle = 300 * time.Millisecond
	s, err := Start(context.Background(), e.client, o)
	if err != nil {
		t.Fatal(err)
	}
	if r := waitDone(t, s); r != (Result{Reason: "idle", Reverted: "ok"}) {
		t.Errorf("result = %+v", r)
	}
}

func TestTTLReachedEndsSession(t *testing.T) {
	g := &fakeGuard{expires: time.Now().Add(time.Second).Unix()}
	e := setup(t, g, nil)
	s, err := Start(context.Background(), e.client, e.options(t))
	if err != nil {
		t.Fatal(err)
	}
	if r := waitDone(t, s); r != (Result{Reason: "ttl", Reverted: "ok"}) {
		t.Errorf("result = %+v", r)
	}
}

func TestAuthAbuseEndsSession(t *testing.T) {
	e := setup(t, &fakeGuard{}, nil)
	s, err := Start(context.Background(), e.client, e.options(t))
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		connectThrough(s.Port, strings.Repeat("y", 32), e.upstream)
	}
	if r := waitDone(t, s); r != (Result{Reason: "auth_abuse", Reverted: "ok"}) {
		t.Errorf("result = %+v", r)
	}
}

func TestBadOptions(t *testing.T) {
	e := setup(t, &fakeGuard{}, nil)
	o := e.options(t)
	o.Apply = []string{"shell", "rm -rf"}
	if _, err := Start(context.Background(), e.client, o); err == nil {
		t.Error("unknown module accepted")
	}
	o = e.options(t)
	o.NoProxyExtra = []string{"a b"}
	if _, err := Start(context.Background(), e.client, o); err == nil {
		t.Error("bad no_proxy accepted")
	}
	o = e.options(t)
	o.Policy = nil
	if _, err := Start(context.Background(), e.client, o); err == nil {
		t.Error("missing policy accepted")
	}
}

func TestTokenAndID(t *testing.T) {
	seen := map[string]bool{}
	tok := regexp.MustCompile(`^[A-Za-z0-9]{32}$`)
	id := regexp.MustCompile(`^[0-9a-f]{16}$`)
	for range 200 {
		k := newToken()
		if !tok.MatchString(k) || seen[k] {
			t.Fatalf("token %q", k)
		}
		seen[k] = true
		if s := newSessionID(); !id.MatchString(s) {
			t.Fatalf("session id %q", s)
		}
	}
}

func TestTTLIsClampedAndSentInSeconds(t *testing.T) {
	for _, tc := range []struct {
		ttl  time.Duration
		want string
	}{
		{0, "28800"}, {time.Second, "60"}, {48 * time.Hour, "86400"}, {90 * time.Minute, "5400"},
	} {
		g := &fakeGuard{}
		e := setup(t, g, nil)
		o := e.options(t)
		o.TTL = tc.ttl
		s, err := Start(context.Background(), e.client, o)
		if err != nil {
			t.Fatal(err)
		}
		if got := g.handshake()["ttl"]; got != tc.want {
			t.Errorf("ttl %v sent as %s, want %s", tc.ttl, got, tc.want)
		}
		s.Stop()
	}
}
