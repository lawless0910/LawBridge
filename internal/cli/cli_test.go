package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/appdir"
	"github.com/lawless0910/LawBridge/internal/buildinfo"
)

// syncBuffer is a bytes.Buffer safe for a command writing while the test
// reads.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// testPaths is a data folder and an empty ~/.ssh in t's temp dir.
func testPaths(t *testing.T) appdir.Paths {
	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	if err := os.Mkdir(ssh, 0o700); err != nil {
		t.Fatal(err)
	}
	return appdir.In(filepath.Join(dir, "data"), ssh)
}

// run runs a command line with stdin as the answers to its questions.
func run(t *testing.T, p appdir.Paths, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var o, e syncBuffer
	code = Run(args, &Env{Stdin: strings.NewReader(stdin), Stdout: &o, Stderr: &e, Paths: p, LocalUser: "tester"})
	return code, o.String(), e.String()
}

func TestVersion(t *testing.T) {
	p := testPaths(t)
	for _, arg := range []string{"version", "--version"} {
		code, out, _ := run(t, p, "", arg)
		if code != ExitOK {
			t.Fatalf("%s: exit %d", arg, code)
		}
		if !strings.HasPrefix(out, "lawbridge "+buildinfo.Version+" ") {
			t.Fatalf("%s: unexpected output %q", arg, out)
		}
	}
}

func TestNoArgsPrintsUsage(t *testing.T) {
	code, _, errOut := run(t, testPaths(t), "")
	if code != ExitUsage || !strings.Contains(errOut, "Usage: lawbridge") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestHelp(t *testing.T) {
	code, out, _ := run(t, testPaths(t), "", "help")
	if code != ExitOK || !strings.Contains(out, "connect") || !strings.Contains(out, "~/.ssh/config") {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
	code, _, errOut := run(t, testPaths(t), "", "connect", "-h")
	if code != ExitOK || !strings.Contains(errOut, "-yes-restart-docker") {
		t.Fatalf("connect -h: exit %d, stderr %q", code, errOut)
	}
}

func TestUnknownCommand(t *testing.T) {
	code, _, errOut := run(t, testPaths(t), "", "frobnicate")
	if code != ExitUsage || !strings.Contains(errOut, `unknown command "frobnicate"`) {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestFlagsAnywhere(t *testing.T) {
	e := &Env{Stderr: &bytes.Buffer{}}
	fl := e.flags("x", "")
	ttl := fl.Duration("ttl", 0, "")
	shell := fl.Bool("no-shell", false, "")
	pos, _, done := parse(fl, []string{"node1", "--ttl", "1h", "--no-shell"}, 1)
	if done || len(pos) != 1 || pos[0] != "node1" || *ttl != time.Hour || !*shell {
		t.Fatalf("pos %v done %v ttl %v shell %v", pos, done, *ttl, *shell)
	}
	if _, code, done := parse(e.flags("x", ""), []string{"a", "b"}, 1); !done || code != ExitUsage {
		t.Fatalf("two hosts: done %v code %d", done, code)
	}
	if _, code, done := parse(e.flags("x", ""), nil, 1); !done || code != ExitUsage {
		t.Fatalf("no host: done %v code %d", done, code)
	}
}

func TestConnectFlagMistakes(t *testing.T) {
	p := testPaths(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"connect", "h", "--apply", "shell,snap"}, `unknown module "snap"`},
		{[]string{"connect", "h", "--apply", "shell,docker"}, "--yes-restart-docker"},
		{[]string{"connect", "h", "--ttl", "30s"}, "between 1m and 24h"},
		{[]string{"connect", "h", "--ttl", "25h"}, "between 1m and 24h"},
		{[]string{"connect", "h", "--idle", "soon"}, "bad --idle"},
		{[]string{"connect"}, "Usage: lawbridge connect"},
		{[]string{"log", "--since", "yesterday"}, "bad --since"},
	} {
		code, _, errOut := run(t, p, "", tc.args...)
		if code != ExitUsage || !strings.Contains(errOut, tc.want) {
			t.Errorf("%v: exit %d, stderr %q (want %q)", tc.args, code, errOut, tc.want)
		}
	}
}

func TestResolve(t *testing.T) {
	p := testPaths(t)
	key := filepath.Join(p.KeyDir, "node_key")
	if err := os.WriteFile(key, []byte("not read here"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := `Host node1
  HostName 10.0.0.5
  User admin
  Port 2222
  IdentityFile ` + filepath.ToSlash(key) + `
  IdentityFile ~/missing_key
  IdentitiesOnly yes
  ProxyJump bastion,inner
Host bastion
  HostName bastion.example
  User jumper
Host old
  ProxyCommand nc %h %p
`
	if err := os.WriteFile(p.SSHConfig, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	e := &Env{Paths: p, LocalUser: "me", UseAgent: true}
	e.con = newConsole(strings.NewReader(""), &bytes.Buffer{})

	cfg, err := e.resolve("node1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Target.String(); got != "admin@10.0.0.5:2222" {
		t.Errorf("target %s", got)
	}
	if len(cfg.Auth.KeyFiles) != 1 || filepath.FromSlash(cfg.Auth.KeyFiles[0]) != key || cfg.Auth.DefaultKeyDir != "" || cfg.Auth.UseAgent {
		t.Errorf("auth %+v (want only the key that exists: no default keys, no agent)", cfg.Auth)
	}
	// ProxyJump bastion,inner: inner is reached through bastion.
	if cfg.Jump == nil || cfg.Jump.Target.String() != "me@inner" ||
		cfg.Jump.Jump == nil || cfg.Jump.Jump.Target.String() != "jumper@bastion.example" || cfg.Jump.Jump.Jump != nil {
		t.Errorf("jump chain wrong: %+v", cfg.Jump)
	}
	if cfg.Jump.Auth.DefaultKeyDir != p.KeyDir || !cfg.Jump.Auth.UseAgent {
		t.Errorf("a host without IdentityFile uses the default keys: %+v", cfg.Jump.Auth)
	}

	// The user and port typed win over the config; --jump replaces ProxyJump.
	cfg, err = e.resolve("root@node1:22", "none")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Target.String() != "root@10.0.0.5" || cfg.Jump != nil {
		t.Errorf("target %s jump %v", cfg.Target, cfg.Jump)
	}
	cfg, err = e.resolve("plain.example", "bastion")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Target.String() != "me@plain.example" || cfg.Jump == nil || cfg.Jump.Target.String() != "jumper@bastion.example" {
		t.Errorf("target %s jump %+v", cfg.Target, cfg.Jump)
	}

	if _, err := e.resolve("old", ""); err == nil || !strings.Contains(err.Error(), "ProxyCommand") {
		t.Errorf("ProxyCommand: %v", err)
	}
	if _, err := e.resolve("bad host", ""); err == nil {
		t.Error("a host with a space was accepted")
	}
}

func TestExplicitPort(t *testing.T) {
	for in, want := range map[string]bool{
		"h": false, "u@h": false, "h:22": true, "u@h:2222": true,
		"::1": false, "[::1]": false, "[::1]:22": true, "u@[fe80::1]:2": true,
	} {
		if got := explicitPort(in); got != want {
			t.Errorf("explicitPort(%q) = %v", in, got)
		}
	}
}

func TestConsole(t *testing.T) {
	var out bytes.Buffer
	c := newConsole(strings.NewReader("first\r\nsecond\nlast"), &out)
	ctx := context.Background()
	for _, want := range []string{"first", "second", "last"} {
		got, err := c.ask(ctx, "? ", true)
		if err != nil || got != want {
			t.Fatalf("got %q %v, want %q", got, err, want)
		}
	}
	if _, err := c.ask(ctx, "? ", false); !errors.Is(err, errNoAnswer) {
		t.Fatalf("after the input ended: %v", err)
	}
	if out.String() != "? \n? \n? \n? \n" {
		t.Errorf("prompts %q", out.String())
	}
}

// A question cancelled while the person types hands the line to the next
// question instead of losing it.
func TestConsoleCancelledQuestion(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	c := newConsole(r, &bytes.Buffer{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.ask(ctx, "? ", false); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	w.WriteString("typed\n")
	got, err := c.ask(context.Background(), "? ", false)
	if err != nil || got != "typed" {
		t.Fatalf("got %q %v", got, err)
	}
}

func TestProfiles(t *testing.T) {
	p := testPaths(t)
	code, out, _ := run(t, p, "", "profiles")
	if code != ExitOK {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"base", "(default)", "ubuntu       ports 80,443  archive.ubuntu.com, *.archive.ubuntu.com", "ttl 8h0m0s, idle 30m0s, rate limit none"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(p.Config); err != nil {
		t.Errorf("config.yaml not written for the person to edit: %v", err)
	}
	os.WriteFile(p.Config, []byte("profiles: [oops"), 0o600)
	if code, _, errOut := run(t, p, "", "profiles"); code != ExitError || !strings.Contains(errOut, "config.yaml") {
		t.Errorf("bad config: exit %d, %q", code, errOut)
	}
}

func TestLog(t *testing.T) {
	p := testPaths(t)
	os.MkdirAll(p.Dir, 0o700)
	write := func(path string, lines ...string) {
		if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(p.Audit+".2", `{"ts":"2026-12-10T08:00:00Z","host":"a@node1","event":"session_start","session_id":"s0"}`)
	write(p.Audit+".1", `{"ts":"2026-12-11T08:00:00Z","host":"a@node1","event":"session_start","session_id":"s1"}`,
		`not json`,
		`{"ts":"2026-12-11T08:00:01Z","host":"b@node2","event":"deny","method":"CONNECT","target":"evil.example:443","reason":"not allowed"}`)
	write(p.Audit, `{"ts":"2026-12-11T09:00:00Z","host":"a@node1","event":"request","method":"CONNECT","target":"archive.ubuntu.com:443","resolved_ip":"203.0.113.9","bytes_up":2048,"bytes_down":3145728,"duration_ms":1500}`)

	code, out, _ := run(t, p, "", "log")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != ExitOK || len(lines) != 4 {
		t.Fatalf("exit %d, %d lines:\n%s", code, len(lines), out)
	}
	if !strings.Contains(lines[0], "session s0") || !strings.Contains(lines[3], "archive.ubuntu.com:443") {
		t.Errorf("not oldest first:\n%s", out)
	}
	if !strings.Contains(lines[3], "↑2.0KB ↓3.0MB  1.5s") || !strings.Contains(lines[2], "(not allowed)") {
		t.Errorf("formatting:\n%s", out)
	}

	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	var o, e syncBuffer
	code = Run([]string{"log", "--host", "NODE1", "--since", "3h"}, &Env{Stdout: &o, Stderr: &e, Paths: p, Now: func() time.Time { return now }})
	if got := strings.Count(o.String(), "\n"); code != ExitOK || got != 2 {
		t.Errorf("--host --since: exit %d, %d lines:\n%s", code, got, o.String())
	}
	code, out, _ = run(t, p, "", "log", "--json", "--host", "node2")
	if code != ExitOK || !strings.HasPrefix(out, `{"ts":"2026-12-11T08:00:01Z","host":"b@node2"`) {
		t.Errorf("--json: %q", out)
	}
	code, _, errOut := run(t, p, "", "log", "--host", "nobody")
	if code != ExitOK || !strings.Contains(errOut, "No events") {
		t.Errorf("no match: exit %d %q", code, errOut)
	}
}

func TestStopWithoutSession(t *testing.T) {
	p := testPaths(t)
	code, _, errOut := run(t, p, "", "stop", "admin@node9")
	if code != ExitError || !strings.Contains(errOut, "no lawbridge connect to admin@node9 is running") {
		t.Fatalf("exit %d, %q", code, errOut)
	}
	// A run file left by a connect that died: stop says so and removes it.
	os.MkdirAll(p.Run, 0o700)
	stale := runFile(p.Run, "admin@node9")
	writePrivate(stale, controlInfo{Host: "admin@node9", PID: 1, Port: closedPort(t), Secret: "x"})
	code, _, errOut = run(t, p, "", "stop", "admin@node9")
	if code != ExitError || !strings.Contains(errOut, "ended without cleaning up") {
		t.Fatalf("stale: exit %d, %q", code, errOut)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("stale run file kept: %v", err)
	}
}

func TestRunFileName(t *testing.T) {
	got := filepath.Base(runFile("x", "admin@fe80::1%eth0:2222"))
	if got != "admin@fe80__1_eth0_2222.json" {
		t.Errorf("run file %q", got)
	}
}
