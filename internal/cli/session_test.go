package cli

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/appdir"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/uplink"
	"github.com/lawless0910/LawBridge/internal/uplink/uplinktest"
)

func closedPort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// echo is a server on the internet, as far as the proxy knows.
func echo(t *testing.T) int {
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

// tunnel is a tool on the server going through the proxy.
func tunnel(port int, token string, upstream int) error {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	auth := base64.StdEncoding.EncodeToString([]byte("lawbridge:" + token))
	fmt.Fprintf(c, "CONNECT upstream.test:%d HTTP/1.1\r\nHost: upstream.test\r\nProxy-Authorization: Basic %s\r\n\r\n", upstream, auth)
	br := bufio.NewReader(c)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, " 200 ") {
		return fmt.Errorf("proxy: %q %v", status, err)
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
	if got, err := br.ReadString('\n'); got != "ping\n" {
		return fmt.Errorf("echo %q %v", got, err)
	}
	return nil
}

type resolver map[string]netip.Addr

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := r[host]; ok {
		return []netip.Addr{a}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

// server is a fake Linux server for the commands, and the data folder of
// this machine.
type server struct {
	t        *testing.T
	host     *uplinktest.Host
	srv      *sshtest.Server
	paths    appdir.Paths
	upstream int
	target   string
}

func newServer(t *testing.T, host *uplinktest.Host) *server {
	s := &server{t: t, host: host, paths: testPaths(t), upstream: echo(t)}
	host.Probe = func(port int, token string) error { return tunnel(port, token, s.upstream) }
	s.srv = sshtest.Start(t, sshtest.Options{Password: "pw", Exec: host.Exec})
	s.target = fmt.Sprintf("tester@127.0.0.1:%d", s.srv.Port())
	return s
}

// env is a command's environment; interrupt, if set, is its Ctrl+C.
func (s *server) env(stdin string, interrupt chan os.Signal) (*Env, *syncBuffer, *syncBuffer) {
	var o, e syncBuffer
	return &Env{
		Stdin:     strings.NewReader(stdin),
		Stdout:    &o,
		Stderr:    &e,
		Paths:     s.paths,
		Interrupt: interrupt,
		LocalUser: "tester",
		Adjust: func(o *uplink.Options) {
			pol, err := policy.New([]policy.Rule{{Pattern: "upstream.test", Ports: []int{s.upstream}}}, []string{"127.0.0.1/32"})
			if err != nil {
				s.t.Error(err)
			}
			o.Policy = pol
			o.Resolver = resolver{"upstream.test": netip.MustParseAddr("127.0.0.1")}
			o.Heartbeat = 20 * time.Millisecond
			o.NextPort = func() int { return closedPort(s.t) }
		},
	}, &o, &e
}

func (s *server) run(stdin string, args ...string) (int, string, string) {
	s.t.Helper()
	e, o, er := s.env(stdin, nil)
	code := Run(args, e)
	return code, o.String(), er.String()
}

// connect starts "lawbridge connect" and waits until the session is up.
type running struct {
	done      chan int
	out, err  *syncBuffer
	interrupt chan os.Signal
}

func (s *server) connect(stdin string, args ...string) *running {
	s.t.Helper()
	r := &running{done: make(chan int, 1), interrupt: make(chan os.Signal, 2)}
	e, o, er := s.env(stdin, r.interrupt)
	r.out, r.err = o, er
	up := make(chan struct{})
	e.Started = func(*controlInfo) { close(up) }
	go func() { r.done <- Run(append([]string{"connect", s.target}, args...), e) }()
	select {
	case <-up:
	case code := <-r.done:
		s.t.Fatalf("connect ended with %d before the session was up\nstdout:\n%s\nstderr:\n%s", code, o, er)
	case <-time.After(15 * time.Second):
		s.t.Fatalf("connect not up\nstdout:\n%s\nstderr:\n%s", o, er)
	}
	return r
}

func (r *running) wait(t *testing.T) int {
	t.Helper()
	select {
	case code := <-r.done:
		return code
	case <-time.After(15 * time.Second):
		t.Fatalf("connect did not end\nstdout:\n%s\nstderr:\n%s", r.out, r.err)
		return -1
	}
}

func contains(t *testing.T, what, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("%s lacks %q:\n%s", what, w, s)
		}
	}
}

func TestInstallConnectStopUninstall(t *testing.T) {
	s := newServer(t, &uplinktest.Host{SudoPassword: "sudopw"})

	// First contact: the host key must be confirmed by typing yes, then
	// the login and sudo passwords.
	code, out, errOut := s.run("yes\npw\nsudopw\n", "install", s.target)
	if code != ExitOK || !s.host.IsInstalled() {
		t.Fatalf("install: exit %d\n%s\n%s", code, out, errOut)
	}
	contains(t, "install stderr", errOut, "has not seen", "SHA256:", "Type yes", "'s password: ", "[sudo] password for tester on 127.0.0.1: ")
	contains(t, "install stdout", out, "Installed on 127.0.0.1", "lawbridge connect "+s.target)

	// Installing again finds it there; the host key is known now.
	code, out, errOut = s.run("pw\n", "install", s.target)
	if code != ExitOK || !strings.Contains(out, "already installed") || strings.Contains(errOut, "has not seen") {
		t.Fatalf("second install: exit %d\n%s\n%s", code, out, errOut)
	}

	code, out, _ = s.run("pw\n", "status", s.target)
	if code != ExitOK {
		t.Fatalf("status: exit %d", code)
	}
	contains(t, "status", out, "(ubuntu 24.04)", "guard:     installed, the same version", "session:   none", "leftovers: none")

	r := s.connect("pw\n", "--idle", "0")
	contains(t, "connect stdout", r.out.String(), "Internet is on for "+s.target, "applied: firewall, shell, apt",
		"allowed: *.archive.ubuntu.com", "sudo apt update works now")
	contains(t, "connect stderr", r.err.String(), "[guard] warning: apt: apt without sudo")
	if strings.Contains(r.out.String(), "without a request") {
		t.Errorf("--idle 0 still mentions the idle time:\n%s", r.out)
	}
	if _, err := os.Stat(runFile(s.paths.Run, s.target)); err != nil {
		t.Errorf("no run file: %v", err)
	}

	// A second connect to the same server is refused by the guard.
	code, _, errOut = s.run("pw\n", "connect", s.target)
	if code != ExitError || !strings.Contains(errOut, "already has an internet session") {
		t.Errorf("second connect: exit %d\n%s", code, errOut)
	}

	code, out, errOut = s.run("", "stop", s.target)
	if code != ExitOK || !strings.Contains(out, "Stopped. "+s.target+" is back to how it was.") {
		t.Fatalf("stop: exit %d\n%s\n%s", code, out, errOut)
	}
	if code := r.wait(t); code != ExitOK {
		t.Errorf("connect exit %d\n%s", code, r.out)
	}
	contains(t, "connect stdout", r.out.String(), "Internet is off for "+s.target+" (asked). The server is back to how it was.",
		"unset http_proxy")
	if _, err := os.Stat(runFile(s.paths.Run, s.target)); !os.IsNotExist(err) {
		t.Errorf("run file left: %v", err)
	}
	if sessions, stops, _ := s.host.Counts(); sessions != 1 || stops != 1 {
		t.Errorf("sessions %d stops %d", sessions, stops)
	}
	if b, err := os.ReadFile(s.paths.Audit); err != nil || !strings.Contains(string(b), `"event":"session_end"`) {
		t.Errorf("audit log: %v\n%s", err, b)
	}

	code, out, errOut = s.run("pw\nsudopw\n", "uninstall", s.target)
	if code != ExitOK || s.host.IsInstalled() || !strings.Contains(out, "Removed lawbridge-guard") {
		t.Fatalf("uninstall: exit %d\n%s\n%s", code, out, errOut)
	}
	code, out, _ = s.run("pw\n", "status", s.target)
	if code != ExitOK || !strings.Contains(out, "guard:     not installed") {
		t.Errorf("status after uninstall: exit %d\n%s", code, out)
	}
}

func TestConnectCtrlC(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true})
	known(t, s)
	r := s.connect("pw\n", "--no-shell", "--ttl", "1h")
	contains(t, "connect stdout", r.out.String(), "applied: firewall, apt", "ends:    after 30m0s without a request")
	if strings.Contains(r.out.String(), "profile.d") {
		t.Errorf("--no-shell still mentions the shell setup:\n%s", r.out)
	}
	if strings.Contains(r.out.String(), "podman") {
		t.Errorf("podman is not on the server and was not asked for by name:\n%s", r.out)
	}
	r.interrupt <- os.Interrupt
	if code := r.wait(t); code != ExitOK {
		t.Errorf("exit %d\n%s\n%s", code, r.out, r.err)
	}
	contains(t, "connect stderr", r.err.String(), "Stopping: the guard is putting 127.0.0.1 back")
	contains(t, "connect stdout", r.out.String(), "Internet is off")
	if strings.Contains(r.out.String(), "unset http_proxy") {
		t.Errorf("--no-shell: no proxy variables to unset:\n%s", r.out)
	}
}

func TestConnectConnectionLost(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true})
	known(t, s)
	r := s.connect("pw\n")
	s.srv.DropConnections()
	if code := r.wait(t); code != ExitError {
		t.Errorf("exit %d", code)
	}
	contains(t, "connect stdout", r.out.String(), "the SSH connection was lost", "within about 20 seconds", "lawbridge status "+s.target)
}

func TestConnectNeedsInstall(t *testing.T) {
	s := newServer(t, &uplinktest.Host{})
	code, _, errOut := s.run("yes\npw\n", "connect", s.target)
	if code != ExitError || !strings.Contains(errOut, "lawbridge-guard is not installed on 127.0.0.1. Run: lawbridge install "+s.target) {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	if sessions, _, _ := s.host.Counts(); sessions != 0 {
		t.Errorf("%d sessions started", sessions)
	}
}

func TestConnectNoDomains(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true, OSRelease: "ID=alpine\nVERSION_ID=3.20\n"})
	known(t, s)
	code, _, errOut := s.run("pw\n", "connect", s.target)
	if code != ExitError || !strings.Contains(errOut, "no domain is allowed for 127.0.0.1 (alpine 3.20, profiles: base)") {
		t.Fatalf("exit %d\n%s", code, errOut)
	}
	// --profile picks one by hand.
	r := s.connect("pw\n", "--profile", "debian")
	contains(t, "connect stdout", r.out.String(), "allowed: deb.debian.org, security.debian.org", "applied: firewall, shell")
	r.interrupt <- os.Interrupt
	r.wait(t)
	code, _, errOut = s.run("pw\n", "connect", s.target, "--profile", "nope")
	if code != ExitError || !strings.Contains(errOut, `no profile named "nope"`) {
		t.Errorf("unknown profile: exit %d\n%s", code, errOut)
	}
}

func TestHostKeyNeedsYes(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true})
	for _, answer := range []string{"y\n", "YES\n", ""} {
		code, _, errOut := s.run(answer, "status", s.target)
		if code != ExitError || !strings.Contains(errOut, "was not trusted; nothing was done") {
			t.Errorf("answer %q: exit %d\n%s", answer, code, errOut)
		}
	}
	if b, _ := os.ReadFile(s.paths.KnownHosts); len(b) != 0 {
		t.Errorf("key recorded without yes: %q", b)
	}
}

func TestStatusAndSweepLeftovers(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true, Leftovers: []string{"apt|file|/etc/apt/apt.conf.d/99lawbridge"}})
	known(t, s)
	code, out, _ := s.run("pw\n", "status", s.target)
	if code != ExitOK || !strings.Contains(out, "leftovers: apt|file|/etc/apt/apt.conf.d/99lawbridge (lawbridge sweep "+s.target+" removes them)") {
		t.Errorf("status: exit %d\n%s", code, out)
	}
	code, out, _ = s.run("pw\n", "sweep", s.target)
	if code != ExitOK || !strings.Contains(out, "Swept 127.0.0.1") {
		t.Errorf("sweep: exit %d\n%s", code, out)
	}
	code, out, _ = s.run("pw\n", "status", s.target)
	if code != ExitOK || !strings.Contains(out, "leftovers: none") {
		t.Errorf("status after sweep: exit %d\n%s", code, out)
	}

	r := s.connect("pw\n")
	code, _, errOut := s.run("pw\n", "sweep", s.target)
	if code != ExitError || !strings.Contains(errOut, "a session is running on 127.0.0.1") {
		t.Errorf("sweep during a session: exit %d\n%s", code, errOut)
	}
	code, out, _ = s.run("pw\n", "status", s.target)
	if code != ExitOK || !strings.Contains(out, "session:   id=0123456789abcdef") {
		t.Errorf("status during a session: exit %d\n%s", code, out)
	}
	r.interrupt <- os.Interrupt
	r.wait(t)
}

func TestWrongPasswords(t *testing.T) {
	s := newServer(t, &uplinktest.Host{SudoPassword: "sudopw"})
	known(t, s)
	code, _, errOut := s.run("pw\nno\nnope\nnah\n", "install", s.target)
	if code != ExitError || !strings.Contains(errOut, "wrong sudo password too many times") || strings.Count(errOut, "Wrong, try again.") != 2 {
		t.Errorf("exit %d\n%s", code, errOut)
	}
	code, _, errOut = s.run("", "status", s.target)
	if code != ExitError || !strings.Contains(errOut, "password: \nlawbridge: cancelled") {
		t.Errorf("no login password: exit %d\n%s", code, errOut)
	}
}

// known trusts the server's host key, as a first install would.
func known(t *testing.T, s *server) {
	t.Helper()
	if code, _, errOut := s.run("yes\npw\n", "status", s.target); code != ExitOK {
		t.Fatalf("status: exit %d\n%s", code, errOut)
	}
}

func TestConnectExplicitModuleMissing(t *testing.T) {
	s := newServer(t, &uplinktest.Host{Installed: true})
	known(t, s)
	r := s.connect("pw\n", "--apply", "shell,podman")
	contains(t, "connect stdout", r.out.String(), "applied: firewall, shell; skipped: podman (not-found)")
	r.interrupt <- os.Interrupt
	r.wait(t)
}
