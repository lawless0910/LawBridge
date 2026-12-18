package desktop

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawOps/internal/sshtest"
	"github.com/lawless0910/LawOps/internal/sshx"
	"github.com/lawless0910/LawOps/internal/store"
	"golang.org/x/crypto/ssh"
)

// fakeUI records events like the webview would, decodes terminal output
// and can answer prompts automatically.
type fakeUI struct {
	t  *testing.T
	m  *Manager
	mu sync.Mutex

	states  map[string][]TabState
	output  map[string]*strings.Builder
	prompts []PromptRequest
	done    []string
	xfers   map[string]Transfer // last report of each transfer
	// The run tool's events, by tab.
	runOut  map[string]*strings.Builder
	runEnds map[string]RunEnd
	runDone []string
	// answer decides how to reply to a prompt; nil leaves it unanswered.
	answer func(PromptRequest) (ok bool, values []string)
	// autoAck acknowledges output as it arrives.
	autoAck bool
}

func (u *fakeUI) Emit(name string, args ...any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	switch name {
	case EventTabState:
		s := args[0].(TabState)
		u.states[s.ID] = append(u.states[s.ID], s)
	case EventTermData:
		id := args[0].(string)
		b, err := base64.StdEncoding.DecodeString(args[1].(string))
		if err != nil {
			u.t.Errorf("bad base64: %v", err)
		}
		if u.output[id] == nil {
			u.output[id] = &strings.Builder{}
		}
		u.output[id].Write(b)
		if u.autoAck {
			go u.m.Ack(id, len(b))
		}
	case EventPrompt:
		req := args[0].(PromptRequest)
		u.prompts = append(u.prompts, req)
		if u.answer != nil {
			go func() {
				ok, vals := u.answer(req)
				u.m.AnswerPrompt(req.ID, ok, vals)
			}()
		}
	case EventPromptDone:
		u.done = append(u.done, args[0].(string))
	case EventRunOutput:
		if u.runOut == nil {
			u.runOut = map[string]*strings.Builder{}
		}
		id := args[1].(string)
		if u.runOut[id] == nil {
			u.runOut[id] = &strings.Builder{}
		}
		u.runOut[id].WriteString(args[2].(string))
	case EventRunEnd:
		if u.runEnds == nil {
			u.runEnds = map[string]RunEnd{}
		}
		u.runEnds[args[1].(string)] = args[2].(RunEnd)
	case EventRunDone:
		u.runDone = append(u.runDone, args[0].(string))
	case EventTransfer:
		x := args[0].(Transfer)
		if u.xfers == nil {
			u.xfers = map[string]Transfer{}
		}
		u.xfers[x.ID] = x
	}
}

func (u *fakeUI) out(id string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if b := u.output[id]; b != nil {
		return b.String()
	}
	return ""
}

func (u *fakeUI) last(id string) TabState {
	u.mu.Lock()
	defer u.mu.Unlock()
	if s := u.states[id]; len(s) > 0 {
		return s[len(s)-1]
	}
	return TabState{}
}

func (u *fakeUI) promptKinds() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	var k []string
	for _, p := range u.prompts {
		k = append(k, p.Kind)
	}
	return k
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (u *fakeUI) waitState(id, state string) TabState {
	u.t.Helper()
	waitFor(u.t, "state "+state, func() bool { return u.last(id).State == state })
	return u.last(id)
}

func (u *fakeUI) waitOutput(id, s string) {
	u.t.Helper()
	waitFor(u.t, fmt.Sprintf("output %q (have %q)", s, u.out(id)), func() bool { return strings.Contains(u.out(id), s) })
}

// trustAndPassword answers host key prompts with yes and passwords with pw.
func trustAndPassword(pw string) func(PromptRequest) (bool, []string) {
	return func(p PromptRequest) (bool, []string) {
		if p.Kind == PromptHostKey {
			return true, nil
		}
		return true, []string{pw}
	}
}

func setup(t *testing.T, srv *sshtest.Server) (*Manager, *fakeUI, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	ui := &fakeUI{t: t, states: map[string][]TabState{}, output: map[string]*strings.Builder{}, autoAck: true}
	st := store.New(filepath.Join(dir, "sessions.json"))
	m := NewManager(Options{
		Emitter:  ui,
		Store:    st,
		HostKeys: sshx.NewHostKeys(filepath.Join(dir, "known_hosts")),
		// KeyDir and UseAgent stay off: tests never touch ~/.ssh or a real agent.
		ClientVersion: "SSH-2.0-Go",
	})
	ui.m = m
	t.Cleanup(m.CloseAll)
	return m, ui, st
}

func quick(srv *sshtest.Server) string {
	return fmt.Sprintf("tester@127.0.0.1:%d", srv.Port())
}

func TestTabLifecycle(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")

	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 100, Rows: 30})
	if err != nil {
		t.Fatal(err)
	}
	if st.Title != quick(srv) || st.ID == "" {
		t.Fatalf("initial state %+v", st)
	}
	s := ui.waitState(st.ID, StateConnected)
	if !strings.HasPrefix(s.HostKey, "ssh-ed25519 SHA256:") || s.ConnectedAt == 0 || !strings.HasPrefix(s.ServerVersion, "SSH-2.0-") {
		t.Fatalf("connected state %+v", s)
	}
	if m.Active() != 1 {
		t.Fatalf("Active = %d", m.Active())
	}
	srv.WaitEvent(t, "pty xterm-256color 100x30")
	ui.waitOutput(st.ID, "$ ")

	m.Write(st.ID, "hello\r")
	ui.waitOutput(st.ID, "you said: hello")

	if err := m.Resize(st.ID, 132, 43); err != nil {
		t.Fatal(err)
	}
	srv.WaitEvent(t, "window-change 132x43")

	// UTF-8 survives the base64 round trip.
	m.Write(st.ID, "xin chào\r")
	ui.waitOutput(st.ID, "you said: xin chào")

	m.Write(st.ID, "exit 2\r")
	s = ui.waitState(st.ID, StateClosed)
	if s.Message != "Phiên đã kết thúc (mã thoát 2)" {
		t.Fatalf("closed message %q", s.Message)
	}
	ui.waitOutput(st.ID, "nhấn Enter để kết nối lại")
	if m.Active() != 0 {
		t.Fatalf("Active = %d after exit", m.Active())
	}
	if got := ui.promptKinds(); strings.Join(got, ",") != "hostkey,secret" {
		t.Fatalf("prompts %v", got)
	}

	// Enter on a closed tab reconnects; the host key is now known.
	m.Write(st.ID, "\r")
	ui.waitState(st.ID, StateConnected)
	if got := ui.promptKinds(); strings.Join(got, ",") != "hostkey,secret,secret" {
		t.Fatalf("prompts after reconnect %v", got)
	}
	m.Write(st.ID, "size\r")
	ui.waitOutput(st.ID, "132x43") // the last size is reused
}

func TestHostKeyRejectedFailsTab(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	ui.answer = func(PromptRequest) (bool, []string) { return false, nil }
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	s := ui.waitState(st.ID, StateFailed)
	if !strings.Contains(s.Message, "host key") {
		t.Fatalf("message %q", s.Message)
	}
	if ui.prompts[0].Fingerprint != ssh.FingerprintSHA256(srv.HostKeys[0].PublicKey()) {
		t.Fatalf("prompt fingerprint %q", ui.prompts[0].Fingerprint)
	}
	ui.waitOutput(st.ID, "Nhấn Enter để thử lại")
}

func TestCloseWithdrawsPrompt(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	// Trust the host but never answer the password prompt.
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Kind == PromptHostKey {
			return true, nil
		}
		select {} // the person walked away
	}
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "password prompt", func() bool { return len(ui.promptKinds()) == 2 })
	m.Close(st.ID)
	waitFor(t, "prompt:done", func() bool {
		ui.mu.Lock()
		defer ui.mu.Unlock()
		return len(ui.done) == 1 && ui.done[0] == ui.prompts[1].ID
	})
	if err := m.Write(st.ID, "x"); err == nil {
		t.Fatal("Write to a closed tab succeeded")
	}
}

func TestSavedSession(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, st := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	saved, err := st.Save(store.Session{Name: "Ceph MON 1", Host: "127.0.0.1", Port: srv.Port(), User: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	ts, err := m.Connect(ConnectRequest{SessionID: saved.ID, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	if ts.Title != "Ceph MON 1" || ts.SessionID != saved.ID {
		t.Fatalf("state %+v", ts)
	}
	ui.waitState(ts.ID, StateConnected)
}

// writeKey writes a new unencrypted ed25519 private key in OpenSSH format.
func writeKey(t *testing.T) (path string, pub ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test")
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "prod_key")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return path, signer.PublicKey()
}

func TestQuickConnectWithKey(t *testing.T) {
	path, pub := writeKey(t)
	srv := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{pub}})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("unused")

	// The server takes only that key, so without it the login fails.
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateFailed)

	st, err = m.Connect(ConnectRequest{Target: quick(srv), KeyPath: " " + path + " ", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)

	// The tab keeps its key for reconnecting.
	m.Write(st.ID, "exit\r")
	ui.waitState(st.ID, StateClosed)
	if err := m.Reconnect(st.ID, 80, 24); err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
}

func TestRetarget(t *testing.T) {
	path, pub := writeKey(t)
	old := sshtest.Start(t, sshtest.Options{Password: "pw"})
	other := sshtest.Start(t, sshtest.Options{AuthorizedKeys: []ssh.PublicKey{pub}})
	m, ui, st := setup(t, old)
	ui.answer = trustAndPassword("pw")

	ts, err := m.Connect(ConnectRequest{Target: quick(old), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(ts.ID, StateConnected)

	// Something that does not resolve leaves the tab connected as it was.
	if _, err := m.Retarget(ts.ID, ConnectRequest{Target: "root@"}); err == nil {
		t.Fatal("bad target accepted")
	}
	if s := ui.last(ts.ID); s.State != StateConnected || s.Target != quick(old) {
		t.Fatalf("after a bad retarget %+v", s)
	}

	// Another server, user and key: the old connection goes, the new one
	// logs in with the key.
	s, err := m.Retarget(ts.ID, ConnectRequest{Target: quick(other), KeyPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != quick(other) || s.Target != quick(other) || s.ID != ts.ID {
		t.Fatalf("retargeted state %+v", s)
	}
	s = ui.waitState(ts.ID, StateConnected)
	if s.Target != quick(other) {
		t.Fatalf("connected to %q", s.Target)
	}
	ui.waitOutput(ts.ID, "Đang kết nối tới "+quick(other))
	m.Write(ts.ID, "hello\r")
	ui.waitOutput(ts.ID, "you said: hello")

	// A saved server: the tab takes its name and id.
	saved, err := st.Save(store.Session{Name: "Ceph MON 1", Host: "127.0.0.1", Port: old.Port(), User: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if s, err = m.Retarget(ts.ID, ConnectRequest{SessionID: saved.ID}); err != nil {
		t.Fatal(err)
	}
	if s.Title != "Ceph MON 1" || s.SessionID != saved.ID {
		t.Fatalf("state %+v", s)
	}
	ui.waitState(ts.ID, StateConnected)
	if m.Active() != 1 {
		t.Fatalf("Active = %d", m.Active())
	}

	m.Close(ts.ID)
	if _, err := m.Retarget(ts.ID, ConnectRequest{Target: quick(old)}); err == nil {
		t.Fatal("closed tab retargeted")
	}
}

func TestConnectValidation(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, _, _ := setup(t, srv)
	for in, want := range map[string]string{
		"10.0.0.5":        "user",
		"root@":           "không hợp lệ",
		"root@host:99999": "không hợp lệ",
	} {
		_, err := m.Connect(ConnectRequest{Target: in})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Connect(%q) err = %v, want mention of %q", in, err, want)
		}
	}
	if _, err := m.Connect(ConnectRequest{SessionID: "nope"}); err == nil {
		t.Error("unknown session accepted")
	}
}

func TestFlowControl(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	m.opts.FlowLimit = 64 << 10
	m.opts.FlowWait = time.Minute
	ui.answer = trustAndPassword("pw")
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
	ui.waitOutput(st.ID, "$ ")

	ui.mu.Lock()
	ui.autoAck = false // the UI stops rendering
	ui.mu.Unlock()
	m.Write(st.ID, "flood 2000000\r")
	time.Sleep(300 * time.Millisecond)
	tb, _ := m.get(st.ID)
	if p := tb.flow.pending(); p > 64<<10+pumpBatch+pumpRead {
		t.Fatalf("%d bytes pending with a 64KiB limit", p)
	}
	if strings.Contains(ui.out(st.ID), "flood done") {
		t.Fatal("output kept flowing without acks")
	}

	// Acknowledge everything; the rest arrives.
	go func() {
		for !strings.Contains(ui.out(st.ID), "flood done") {
			m.Ack(st.ID, tb.flow.pending())
			time.Sleep(2 * time.Millisecond)
		}
	}()
	ui.waitOutput(st.ID, "flood done")
	if n := strings.Count(ui.out(st.ID), "x"); n < 2000000 {
		t.Fatalf("lost output: %d x", n)
	}
}

// slowTermUI records terminal output events, taking a while over each one
// like a busy webview.
type slowTermUI struct {
	mu    sync.Mutex
	n     int
	out   strings.Builder
	delay time.Duration
}

func (u *slowTermUI) Emit(name string, args ...any) {
	if name != EventTermData {
		return
	}
	time.Sleep(u.delay)
	b, _ := base64.StdEncoding.DecodeString(args[1].(string))
	u.mu.Lock()
	u.n++
	u.out.Write(b)
	u.mu.Unlock()
}

func (u *slowTermUI) events() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.n
}

// smallReads returns its pieces one read at a time, as a chatty shell does.
type smallReads struct{ left int }

func (r *smallReads) Read(p []byte) (int, error) {
	if r.left == 0 {
		return 0, io.EOF
	}
	r.left--
	return copy(p, "0123456789"), nil
}

func TestPumpBatchesSmallReads(t *testing.T) {
	ui := &slowTermUI{delay: time.Millisecond}
	m := &Manager{opts: Options{Emitter: ui, FlowLimit: DefaultFlowLimit, FlowWait: time.Second}}
	tb := &tab{m: m, id: "t1", gen: 1}
	tb.pump(1, &smallReads{left: 5000})
	if got, want := ui.out.String(), strings.Repeat("0123456789", 5000); got != want {
		t.Fatalf("output: %d bytes, want %d in order", len(got), len(want))
	}
	if ui.n > 500 {
		t.Fatalf("%d events for 5000 small reads: output not batched", ui.n)
	}
}

func TestPumpSendsALoneEchoAtOnce(t *testing.T) {
	ui := &slowTermUI{}
	m := &Manager{opts: Options{Emitter: ui, FlowLimit: DefaultFlowLimit, FlowWait: time.Second}}
	tb := &tab{m: m, id: "t1", gen: 1}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { tb.pump(1, pr); close(done) }()
	pw.Write([]byte("a"))
	deadline := time.Now().Add(time.Second)
	for ui.events() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("a lone echo was held back")
		}
		time.Sleep(time.Millisecond)
	}
	pw.Close()
	<-done
}

func TestConnectionDropped(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	ui.waitOutput(st.ID, "$ ")
	m.Write(st.ID, "drop\r")
	s := ui.waitState(st.ID, StateClosed)
	if s.Message != "Mất kết nối tới server" {
		t.Fatalf("message %q", s.Message)
	}
}

func TestDescribeError(t *testing.T) {
	tg := sshx.Target{User: "root", Host: "node1", Port: 22}
	tests := []struct {
		err  error
		want string
	}{
		{&sshx.HostKeyChangedError{Host: "node1", KeyType: "ssh-ed25519", Fingerprint: "SHA256:x", KnownIn: []string{"kh:3"}}, "CẢNH BÁO"},
		{fmt.Errorf("ssh: handshake failed: %w", sshx.ErrHostKeyRejected), "chưa tin tưởng"},
		{fmt.Errorf("wrapped: %w", sshx.ErrCancelled), "Đã huỷ đăng nhập"},
		{&sshx.AuthError{Err: errors.New("ssh: unable to authenticate, attempted methods [none publickey password], no supported methods remain")}, "Đã thử: key, mật khẩu"},
		{&sshx.KeyFileError{Path: "k.ppk", Err: sshx.ErrPuTTYKey}, "PuTTYgen"},
		{&sshx.KeyFileError{Path: "k", Err: fs.ErrNotExist}, "Không tìm thấy file key"},
		{errors.New("connect node1:22: dial tcp: connectex: No connection could be made because the target machine actively refused it."), "từ chối kết nối ở cổng 22"},
		{errors.New("something odd"), "Lỗi kết nối tới root@node1: something odd"},
	}
	for _, tt := range tests {
		if got := describeError(tt.err, tg); !strings.Contains(got, tt.want) {
			t.Errorf("describeError(%v) = %q, want %q", tt.err, got, tt.want)
		}
	}
}

func TestExitMessage(t *testing.T) {
	if got := exitMessage(nil); got != "Phiên đã kết thúc" {
		t.Error(got)
	}
	if got := exitMessage(io.EOF); got != "Mất kết nối tới server" {
		t.Error(got)
	}
	if got := exitMessage(&ssh.ExitMissingError{}); got != "Mất kết nối tới server" {
		t.Error(got)
	}
}

func TestConnectAliasThroughJump(t *testing.T) {
	bastion := sshtest.Start(t, sshtest.Options{Password: "pw", DirectTCPIP: true})
	target := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, st := setup(t, target)
	ui.answer = trustAndPassword("pw")
	conf := filepath.Join(t.TempDir(), "config")
	os.WriteFile(conf, []byte(fmt.Sprintf(
		"Host lab\n  HostName 127.0.0.1\n  Port %d\n  User tester\n  ProxyJump bastion\n"+
			"Host bastion\n  HostName 127.0.0.1\n  Port %d\n  User tester\n", target.Port(), bastion.Port())), 0o600)
	m.opts.SSHConfig = conf

	s, err := m.Connect(ConnectRequest{Target: "lab", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	if s.Title != "lab" || s.Target != fmt.Sprintf("tester@127.0.0.1:%d", target.Port()) {
		t.Errorf("title %q target %q", s.Title, s.Target)
	}
	ui.waitState(s.ID, StateConnected)
	ui.waitOutput(s.ID, fmt.Sprintf("qua tester@127.0.0.1:%d", bastion.Port()))
	want := fmt.Sprintf("direct-tcpip 127.0.0.1:%d", target.Port())
	if !slices.Contains(bastion.Events(), want) {
		t.Errorf("bastion events %v, want %q", bastion.Events(), want)
	}

	// A saved session's own jump list replaces the config's.
	saved, err := st.Save(store.Session{Host: "lab", User: "tester", Port: target.Port(), Jump: "none"})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := m.Connect(ConnectRequest{SessionID: saved.ID, Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(s2.ID, StateConnected)
	if c := strings.Count(strings.Join(bastion.Events(), "\n"), "direct-tcpip "); c != 1 {
		t.Errorf("jump none still went through the bastion (%d channels)", c)
	}
	if _, err := st.Save(store.Session{Host: "h", User: "u", Jump: "a@"}); err == nil {
		t.Error("bad jump host saved")
	}
}
