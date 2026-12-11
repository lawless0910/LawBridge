package sshx

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

func TestParseTarget(t *testing.T) {
	tests := []struct {
		in   string
		want Target
		err  bool
	}{
		{in: "root@10.0.0.5", want: Target{"root", "10.0.0.5", 22}},
		{in: " admin@node1:2222 ", want: Target{"admin", "node1", 2222}},
		{in: "node1", want: Target{"", "node1", 22}},
		{in: "u@[fe80::1]:2200", want: Target{"u", "fe80::1", 2200}},
		{in: "u@[::1]", want: Target{"u", "::1", 22}},
		{in: "u@fe80::1", want: Target{"u", "fe80::1", 22}},
		{in: "me@corp.local@jump", want: Target{"me@corp.local", "jump", 22}},
		{in: "", err: true},
		{in: "@host", err: true},
		{in: "u@", err: true},
		{in: "u@host:0", err: true},
		{in: "u@host:99999", err: true},
		{in: "u@host:abc", err: true},
		{in: "u@ho st", err: true},
		{in: "u@[::1", err: true},
		{in: "u@[::1]x", err: true},
		{in: "u v@host", err: true},
	}
	for _, tt := range tests {
		got, err := ParseTarget(tt.in)
		if tt.err {
			if err == nil {
				t.Errorf("ParseTarget(%q) = %+v, want error", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("ParseTarget(%q) = %+v, %v; want %+v", tt.in, got, err, tt.want)
		}
	}
}

func TestTargetString(t *testing.T) {
	for in, want := range map[Target]string{
		{"root", "h", 22}:      "root@h",
		{"root", "h", 2222}:    "root@h:2222",
		{"u", "::1", 22}:       "u@[::1]",
		{"u", "fe80::1", 2200}: "u@[fe80::1]:2200",
	} {
		if got := in.String(); got != want {
			t.Errorf("%+v.String() = %q, want %q", in, got, want)
		}
		back, err := ParseTarget(want)
		if err != nil || back != in {
			t.Errorf("round trip %q = %+v, %v", want, back, err)
		}
	}
}

// fakePrompter answers prompts from canned values and records requests.
type fakePrompter struct {
	mu        sync.Mutex
	trust     bool
	secrets   []string // consumed in order; cancel when exhausted
	answers   []string // keyboard-interactive answers, consumed in order
	block     bool     // ConfirmHostKey blocks until ctx is done
	hostKeys  []HostKeyRequest
	secretReq []SecretRequest
	chalReq   []ChallengeRequest
}

func (f *fakePrompter) ConfirmHostKey(ctx context.Context, req HostKeyRequest) (bool, error) {
	f.mu.Lock()
	f.hostKeys = append(f.hostKeys, req)
	block, trust := f.block, f.trust
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return trust, nil
}

func (f *fakePrompter) Secret(_ context.Context, req SecretRequest) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretReq = append(f.secretReq, req)
	if len(f.secrets) == 0 {
		return "", false, nil
	}
	s := f.secrets[0]
	f.secrets = f.secrets[1:]
	return s, true, nil
}

func (f *fakePrompter) Challenge(_ context.Context, req ChallengeRequest) ([]string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.chalReq = append(f.chalReq, req)
	if len(f.answers) == 0 {
		return nil, false, nil
	}
	a := f.answers[0]
	f.answers = f.answers[1:]
	return []string{a}, true, nil
}

func target(t *testing.T, s *sshtest.Server) Target {
	t.Helper()
	return Target{User: "tester", Host: "127.0.0.1", Port: s.Port()}
}

func baseConfig(t *testing.T, s *sshtest.Server, p Prompter) Config {
	t.Helper()
	return Config{
		Target:   target(t, s),
		HostKeys: NewHostKeys(filepath.Join(t.TempDir(), "known_hosts")),
		Prompter: p,
		Auth:     AuthOptions{AllowPassword: true}, // never the real agent or ~/.ssh
	}
}

func dial(t *testing.T, cfg Config) (*Client, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := Dial(ctx, cfg)
	if c != nil {
		t.Cleanup(func() { c.Close() })
	}
	return c, err
}

func TestUnknownHostIsConfirmedAndRemembered(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: true, secrets: []string{"pw", "pw"}}
	cfg := baseConfig(t, srv, p)

	c, err := dial(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if len(p.hostKeys) != 1 {
		t.Fatalf("host key prompts = %d, want 1", len(p.hostKeys))
	}
	if got, want := ssh.FingerprintSHA256(p.hostKeys[0].Key), ssh.FingerprintSHA256(srv.HostKeys[0].PublicKey()); got != want {
		t.Fatalf("prompted for %s, server key is %s", got, want)
	}
	data, _ := os.ReadFile(cfg.HostKeys.Path)
	if !strings.Contains(string(data), "[127.0.0.1]:") {
		t.Fatalf("known_hosts not written: %q", data)
	}

	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
	if len(p.hostKeys) != 1 {
		t.Fatalf("prompted again for a known host")
	}
}

func TestUnknownHostRejected(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: false}
	cfg := baseConfig(t, srv, p)
	_, err := dial(t, cfg)
	if !errors.Is(err, ErrHostKeyRejected) {
		t.Fatalf("err = %v, want ErrHostKeyRejected", err)
	}
	if data, _ := os.ReadFile(cfg.HostKeys.Path); len(data) != 0 {
		t.Fatalf("rejected key was recorded: %q", data)
	}
	if len(p.secretReq) != 0 {
		t.Fatal("asked for a password after the host key was rejected")
	}
}

func TestChangedHostKeyIsRefused(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: true, secrets: []string{"pw"}}
	cfg := baseConfig(t, srv, p)
	other := sshtest.NewHostKey(t)
	line := knownhosts.Line([]string{cfg.Target.Addr()}, other.PublicKey()) + "\n"
	if err := os.WriteFile(cfg.HostKeys.Path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := dial(t, cfg)
	var ce *HostKeyChangedError
	if !errors.As(err, &ce) {
		t.Fatalf("err = %v, want HostKeyChangedError", err)
	}
	if ce.Fingerprint != ssh.FingerprintSHA256(srv.HostKeys[0].PublicKey()) || len(ce.KnownIn) != 1 {
		t.Fatalf("bad error details: %+v", ce)
	}
	if len(p.hostKeys) != 0 || len(p.secretReq) != 0 {
		t.Fatal("prompted despite a changed host key")
	}
}

func TestExtraKnownHostsIsReadOnly(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{secrets: []string{"pw"}}
	cfg := baseConfig(t, srv, p)
	extra := filepath.Join(t.TempDir(), "user_known_hosts")
	line := knownhosts.Line([]string{cfg.Target.Addr()}, srv.HostKeys[0].PublicKey()) + "\n"
	if err := os.WriteFile(extra, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.HostKeys.Extra = []string{extra, filepath.Join(t.TempDir(), "missing")}
	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
	if len(p.hostKeys) != 0 {
		t.Fatal("prompted for a host known in the extra file")
	}
	if data, _ := os.ReadFile(cfg.HostKeys.Path); len(data) != 0 {
		t.Fatalf("known host copied into our file: %q", data)
	}
}

func TestKnownKeyTypeIsPreferred(t *testing.T) {
	// The server has ECDSA and Ed25519 host keys; we only know the Ed25519
	// one. Without algorithm pinning the client would pick ECDSA and report
	// a false "host key changed".
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ecSigner, _ := ssh.NewSignerFromKey(ecKey)
	edSigner := sshtest.NewHostKey(t)
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", HostKeys: []ssh.Signer{ecSigner, edSigner}})
	p := &fakePrompter{secrets: []string{"pw"}}
	cfg := baseConfig(t, srv, p)
	line := knownhosts.Line([]string{cfg.Target.Addr()}, edSigner.PublicKey()) + "\n"
	if err := os.WriteFile(cfg.HostKeys.Path, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := dial(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if c.HostKey.Type() != ssh.KeyAlgoED25519 {
		t.Fatalf("negotiated %s", c.HostKey.Type())
	}
}

func TestPasswordRetryThenSuccess(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "right"})
	p := &fakePrompter{trust: true, secrets: []string{"wrong", "right"}}
	if _, err := dial(t, baseConfig(t, srv, p)); err != nil {
		t.Fatal(err)
	}
	if len(p.secretReq) != 2 || p.secretReq[1].Attempt != 2 || p.secretReq[0].Kind != SecretPassword {
		t.Fatalf("secret requests: %+v", p.secretReq)
	}
}

func TestPasswordCancel(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "right"})
	p := &fakePrompter{trust: true} // no secrets: cancels
	_, err := dial(t, baseConfig(t, srv, p))
	if !errors.Is(err, ErrCancelled) {
		t.Fatalf("err = %v, want ErrCancelled", err)
	}
}

func TestPasswordsDisabled(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "right"})
	p := &fakePrompter{trust: true, secrets: []string{"right"}}
	cfg := baseConfig(t, srv, p)
	cfg.Auth.AllowPassword = false
	_, err := dial(t, cfg)
	var ae *AuthError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want AuthError", err)
	}
	if len(p.secretReq) != 0 {
		t.Fatal("asked for a password although passwords are disabled")
	}
}

func TestKeyboardInteractive(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{KbdPassword: "otp"})
	p := &fakePrompter{trust: true, answers: []string{"otp"}}
	if _, err := dial(t, baseConfig(t, srv, p)); err != nil {
		t.Fatal(err)
	}
	if len(p.chalReq) != 1 || p.chalReq[0].Questions[0] != "Password: " || p.chalReq[0].Echo[0] {
		t.Fatalf("challenges: %+v", p.chalReq)
	}
}

func writeKey(t *testing.T, passphrase string) (path string, pub ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var block *pem.Block
	if passphrase == "" {
		block, err = ssh.MarshalPrivateKey(priv, "test")
	} else {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "test", []byte(passphrase))
	}
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "id_test")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	return path, signer.PublicKey()
}

func TestKeyFileAuth(t *testing.T) {
	path, pub := writeKey(t, "")
	srv := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{pub}})
	p := &fakePrompter{trust: true}
	cfg := baseConfig(t, srv, p)
	cfg.Auth = AuthOptions{KeyFiles: []string{path}}
	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
	if len(p.secretReq) != 0 {
		t.Fatal("prompted for an unencrypted key")
	}
}

func TestEncryptedKeyFile(t *testing.T) {
	path, pub := writeKey(t, "hunter2")
	srv := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{pub}})
	p := &fakePrompter{trust: true, secrets: []string{"nope", "hunter2"}}
	cfg := baseConfig(t, srv, p)
	cfg.Auth = AuthOptions{KeyFiles: []string{path}}
	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
	if len(p.secretReq) != 2 || p.secretReq[0].Kind != SecretPassphrase || p.secretReq[0].KeyFile != path {
		t.Fatalf("secret requests: %+v", p.secretReq)
	}
}

func TestDefaultKeyDir(t *testing.T) {
	path, pub := writeKey(t, "")
	dir := t.TempDir()
	if err := os.Rename(path, filepath.Join(dir, "id_ed25519")); err != nil {
		t.Fatal(err)
	}
	srv := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{pub}})
	cfg := baseConfig(t, srv, &fakePrompter{trust: true})
	cfg.Auth = AuthOptions{DefaultKeyDir: dir}
	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestPuTTYKeyIsExplained(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	path := filepath.Join(t.TempDir(), "key.ppk")
	os.WriteFile(path, []byte("PuTTY-User-Key-File-3: ssh-ed25519\nEncryption: none\n"), 0o600)
	cfg := baseConfig(t, srv, &fakePrompter{trust: true})
	cfg.Auth = AuthOptions{KeyFiles: []string{path}}
	_, err := dial(t, cfg)
	if !errors.Is(err, ErrPuTTYKey) {
		t.Fatalf("err = %v, want ErrPuTTYKey", err)
	}
}

func TestMissingKeyFile(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	cfg := baseConfig(t, srv, &fakePrompter{trust: true})
	cfg.Auth = AuthOptions{KeyFiles: []string{filepath.Join(t.TempDir(), "nope")}}
	_, err := dial(t, cfg)
	var ke *KeyFileError
	if !errors.As(err, &ke) {
		t.Fatalf("err = %v, want KeyFileError", err)
	}
}

func TestAgentAuth(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	keyring := agent.NewKeyring()
	if err := keyring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(t.TempDir(), "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); agent.ServeAgent(keyring, c) }()
		}
	}()
	signer, _ := ssh.NewSignerFromKey(priv)
	srv := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{signer.PublicKey()}})
	cfg := baseConfig(t, srv, &fakePrompter{trust: true})
	cfg.Auth = AuthOptions{UseAgent: true, AgentPath: sock}
	if _, err := dial(t, cfg); err != nil {
		t.Fatal(err)
	}
}

func TestShell(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	c, err := dial(t, baseConfig(t, srv, &fakePrompter{trust: true, secrets: []string{"pw"}}))
	if err != nil {
		t.Fatal(err)
	}
	sh, err := c.OpenShell("xterm-256color", 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()
	srv.WaitEvent(t, "pty xterm-256color 80x24")
	out := bufio.NewReader(sh.Stdout)
	expect := func(s string) {
		t.Helper()
		var got strings.Builder
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(got.String(), s) {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %q, got %q", s, got.String())
			}
			b, err := out.ReadByte()
			if err != nil {
				t.Fatalf("waiting for %q: %v (got %q)", s, err, got.String())
			}
			got.WriteByte(b)
		}
	}
	expect("$ ")
	io.WriteString(sh.Stdin, "hello\r")
	expect("you said: hello")
	if err := sh.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	srv.WaitEvent(t, "window-change 120x40")
	io.WriteString(sh.Stdin, "size\r")
	expect("120x40")
	io.WriteString(sh.Stdin, "exit 3\r")
	err = sh.Wait()
	var ee *ssh.ExitError
	if !errors.As(err, &ee) || ee.ExitStatus() != 3 {
		t.Fatalf("Wait = %v, want exit status 3", err)
	}
	for _, e := range srv.Events() {
		if strings.HasPrefix(e, "reject channel") || e == "request auth-agent-req@openssh.com" || e == "request x11-req" {
			t.Fatalf("client asked for forwarding: %q", e)
		}
	}
}

// freezer is a TCP relay that can stop forwarding without closing, like a
// network that silently drops packets.
type freezer struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	frozen bool
}

func (f *freezer) serve() {
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		up, err := net.Dial("tcp", f.target)
		if err != nil {
			c.Close()
			continue
		}
		go f.copy(up, c)
		go f.copy(c, up)
	}
}

func (f *freezer) copy(dst, src net.Conn) {
	defer dst.Close()
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		f.mu.Lock()
		frozen := f.frozen
		f.mu.Unlock()
		if n > 0 && !frozen {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func TestKeepaliveDetectsDeadNetwork(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	fz := &freezer{ln: ln, target: srv.Addr}
	go fz.serve()

	cfg := baseConfig(t, srv, &fakePrompter{trust: true, secrets: []string{"pw"}})
	cfg.KeepAlive = 100 * time.Millisecond
	cfg.KeepAliveMax = 3
	cfg.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, ln.Addr().String())
	}
	c, err := dial(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv.WaitEvent(t, "global keepalive@openssh.com")
	fz.mu.Lock()
	fz.frozen = true
	fz.mu.Unlock()
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("keepalive did not close a dead connection")
	}
}

func TestDialCancelledDuringPrompt(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	cfg := baseConfig(t, srv, &fakePrompter{block: true})
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(200 * time.Millisecond); cancel() }()
	start := time.Now()
	_, err := Dial(ctx, cfg)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancel did not abort promptly")
	}
}

func TestConnectRefused(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := ln.Addr().(*net.TCPAddr)
	ln.Close()
	cfg := Config{
		Target:         Target{User: "u", Host: "127.0.0.1", Port: addr.Port},
		HostKeys:       NewHostKeys(filepath.Join(t.TempDir(), "kh")),
		ConnectTimeout: 3 * time.Second,
	}
	_, err := Dial(context.Background(), cfg)
	var oe *net.OpError
	if !errors.As(err, &oe) {
		t.Fatalf("err = %v, want a net.OpError", err)
	}
}

func TestProxyJump(t *testing.T) {
	jumpSrv := sshtest.Start(t, sshtest.Options{Password: "jump-pw", DirectTCPIP: true})
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: true, secrets: []string{"jump-pw", "pw"}}
	cfg := baseConfig(t, srv, p)
	jcfg := baseConfig(t, jumpSrv, p)
	jcfg.HostKeys = cfg.HostKeys
	cfg.Jump = &jcfg
	c, err := dial(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	jumpSrv.WaitEvent(t, "direct-tcpip 127.0.0.1:"+strconv.Itoa(srv.Port()))
	// Both host keys were confirmed, the jump host's first.
	if len(p.hostKeys) != 2 || !strings.Contains(p.hostKeys[0].Host, strconv.Itoa(jumpSrv.Port())) ||
		!strings.Contains(p.hostKeys[1].Host, strconv.Itoa(srv.Port())) {
		t.Fatalf("host keys asked: %+v", p.hostKeys)
	}
	if len(p.secretReq) != 2 || p.secretReq[0].Target.Port != jumpSrv.Port() || p.secretReq[1].Target.Port != srv.Port() {
		t.Fatalf("passwords asked: %+v", p.secretReq)
	}
	sess, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	sess.Close()
	srv.WaitEvent(t, "auth password ok")
	// Closing the client closes the jump connection too.
	c.Close()
	closed := make(chan struct{})
	go func() {
		c.jump.Wait()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the jump connection is still open")
	}
}

func TestProxyJumpHostKeyChanged(t *testing.T) {
	jumpSrv := sshtest.Start(t, sshtest.Options{Password: "jump-pw", DirectTCPIP: true})
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: true, secrets: []string{"jump-pw"}}
	cfg := baseConfig(t, srv, p)
	jcfg := baseConfig(t, jumpSrv, p)
	// The jump host is known with another key.
	other := sshtest.NewHostKey(t)
	line := knownhosts.Line([]string{knownhosts.Normalize(jcfg.Target.Addr())}, other.PublicKey())
	if err := os.WriteFile(jcfg.HostKeys.Path, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.Jump = &jcfg
	_, err := dial(t, cfg)
	var je *JumpError
	var hk *HostKeyChangedError
	if !errors.As(err, &je) || !errors.As(err, &hk) {
		t.Fatalf("err = %v", err)
	}
	if len(srv.Events()) != 0 {
		t.Errorf("the target was reached: %v", srv.Events())
	}
}

func TestProxyJumpRefused(t *testing.T) {
	jumpSrv := sshtest.Start(t, sshtest.Options{Password: "jump-pw"}) // no direct-tcpip
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	p := &fakePrompter{trust: true, secrets: []string{"jump-pw"}}
	cfg := baseConfig(t, srv, p)
	jcfg := baseConfig(t, jumpSrv, p)
	cfg.Jump = &jcfg
	if _, err := dial(t, cfg); err == nil {
		t.Fatal("connected through a jump host that refuses forwarding")
	}
	jumpSrv.WaitEvent(t, "reject channel direct-tcpip")
	cfg.DialContext = (&net.Dialer{}).DialContext
	if _, err := dial(t, cfg); err == nil || !strings.Contains(err.Error(), "exclusive") {
		t.Errorf("Jump with DialContext: %v", err)
	}
}
