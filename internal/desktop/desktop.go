// Package desktop is the UI-independent core of the LawOps desktop app:
// terminal tabs backed by SSH shells, prompts routed to the UI, and output
// flow control. The Wails layer only adapts it to the webview.
//
// Data flow for one tab:
//
//	UI keystrokes --Write--> shell stdin
//	shell stdout --EventTermData (base64)--> UI, which calls Ack(n) once it
//	has rendered n bytes; reading pauses while too much is unacknowledged.
package desktop

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawOps/internal/netcfg"
	"github.com/lawless0910/LawOps/internal/sshhost"
	"github.com/lawless0910/LawOps/internal/sshx"
	"github.com/lawless0910/LawOps/internal/store"
	"github.com/lawless0910/LawOps/internal/uplink"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Event names sent to the UI.
const (
	EventTabState   = "tab:state"   // TabState
	EventTermData   = "term:data"   // tab ID, base64 bytes
	EventPrompt     = "prompt"      // PromptRequest
	EventPromptDone = "prompt:done" // prompt ID: close it, it is no longer wanted
)

// Tab states.
const (
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateClosed     = "closed"
	StateFailed     = "failed"
)

// TermType is the TERM value requested for every shell; the UI is xterm.js.
const TermType = "xterm-256color"

// Default flow control: pause reading a shell when the UI has this much
// output it has not acknowledged, for at most FlowWait at a time.
const (
	DefaultFlowLimit = 1 << 20
	DefaultFlowWait  = 3 * time.Second
)

// Emitter delivers events to the UI. Emit must not block for long.
type Emitter interface {
	Emit(name string, args ...any)
}

// Options configures a Manager.
type Options struct {
	Emitter  Emitter
	Store    *store.Store
	HostKeys *sshx.HostKeys
	KeyDir   string // default identities (~/.ssh); "" disables
	// SSHConfig is the OpenSSH client config (~/.ssh/config) that
	// aliases, users, ports, keys and ProxyJump come from; "" means none.
	SSHConfig     string
	UseAgent      bool
	ClientVersion string

	FlowLimit int
	FlowWait  time.Duration
	// DialConfig, if set, adjusts the config of every host a tab
	// connects to, jump hosts included (tests).
	DialConfig func(*sshx.Config)
	// Uplink enables the Internet button; nil disables it.
	Uplink *UplinkOptions
}

// Manager owns all terminal tabs.
type Manager struct {
	opts    Options
	prompts *prompts

	mu   sync.Mutex
	tabs map[string]*tab

	xmu       sync.Mutex
	transfers map[string]*transfer

	rmu  sync.Mutex
	runs map[string]*run
}

// NewManager returns a Manager.
func NewManager(o Options) *Manager {
	if o.FlowLimit <= 0 {
		o.FlowLimit = DefaultFlowLimit
	}
	if o.FlowWait <= 0 {
		o.FlowWait = DefaultFlowWait
	}
	return &Manager{
		opts:      o,
		prompts:   &prompts{emit: o.Emitter.Emit, pending: map[string]*pending{}},
		tabs:      map[string]*tab{},
		transfers: map[string]*transfer{},
		runs:      map[string]*run{},
	}
}

// ConnectRequest opens a tab: either a saved session or a quick target.
type ConnectRequest struct {
	SessionID string `json:"session_id,omitempty"`
	Target    string `json:"target,omitempty"` // user@host[:port]
	KeyPath   string `json:"key_path,omitempty"`
	Jump      string `json:"jump,omitempty"` // ProxyJump for a quick target
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
}

// TabState is what the UI shows for a tab.
type TabState struct {
	ID            string `json:"id"`
	Title         string `json:"title"`
	Target        string `json:"target"`
	SessionID     string `json:"session_id,omitempty"`
	State         string `json:"state"`
	Message       string `json:"message,omitempty"`
	HostKey       string `json:"host_key,omitempty"`
	ServerVersion string `json:"server_version,omitempty"`
	ConnectedAt   int64  `json:"connected_at,omitempty"` // unix ms

	Internet InternetState `json:"internet"`
}

type tab struct {
	m       *Manager
	id      string
	title   string
	target  sshx.Target
	dial    sshx.Config // resolved, with jump hosts; see run
	keyPath string
	session string

	mu     sync.Mutex
	emitMu sync.Mutex // orders state events; taken while holding mu
	state  TabState
	cols   int
	rows   int
	gen    int                // connection attempt counter
	cancel context.CancelFunc // cancels the current attempt
	client *sshx.Client
	shell  *sshx.Shell
	closed bool

	// The internet session on this connection, or the one starting.
	net        *uplink.Session
	netCancel  context.CancelFunc
	netDomains []string

	// SFTP on the current connection (files.go), opened on first use.
	sftpMu   sync.Mutex
	sftp     *sftp.Client
	sftpOf   *sshx.Client
	sftpRoot bool   // sftp runs as root through sudo
	sftpStop func() // closes sftp and what it runs on

	// The tools' root shell (net.go) and the network configuration
	// last read through it.
	toolMu  sync.Mutex
	root    *rootShell
	netSnap *netcfg.Snapshot
	tools   map[string]bool // the tools open on this tab (toolOpen)

	// The disk tool's grow plan (disk.go).
	diskMu sync.Mutex
	disk   *diskRun

	// Running SSH tunnels (tunnel.go), by tunnel ID.
	tunMu   sync.Mutex
	tunnels map[string]*sshTunnel

	flow flow
}

// Connect creates a tab and starts connecting it in the background.
func (m *Manager) Connect(req ConnectRequest) (TabState, error) {
	t := &tab{m: m, id: newID(), cols: 80, rows: 24}
	if err := m.aim(t, req); err != nil {
		return TabState{}, err
	}
	t.state = t.fresh()
	m.mu.Lock()
	m.tabs[t.id] = t
	m.mu.Unlock()
	t.start(req.Cols, req.Rows)
	return t.snapshot(), nil
}

// aim resolves where req points and sets it on t, a tab no other
// goroutine can see yet.
func (m *Manager) aim(t *tab, req ConnectRequest) error {
	var arg, jump, keyPath, title, session string
	if req.SessionID != "" {
		if m.opts.Store == nil {
			return errors.New("không có kho phiên đã lưu")
		}
		s, err := m.opts.Store.Get(req.SessionID)
		if err != nil {
			return fmt.Errorf("không tìm thấy phiên đã lưu: %w", err)
		}
		// The port only when it is not 22, so a Port line in
		// ~/.ssh/config still applies to sessions saved with the default.
		arg, jump = s.Target().String(), s.Jump
		keyPath, title, session = s.KeyPath, s.Name, s.ID
	} else {
		typed, err := sshx.ParseTarget(req.Target)
		if err != nil {
			return fmt.Errorf("địa chỉ không hợp lệ: %v", err)
		}
		arg, jump = strings.TrimSpace(req.Target), strings.TrimSpace(req.Jump)
		keyPath, title = strings.TrimSpace(req.KeyPath), typed.String()
	}
	cfg, err := m.resolver().Resolve(arg, jump)
	switch {
	case errors.Is(err, sshhost.ErrNoUser):
		return errors.New("hãy nhập cả user, ví dụ root@10.0.0.5 (hoặc đặt User cho máy này trong ~/.ssh/config)")
	case err != nil:
		return fmt.Errorf("không kết nối được tới %s: %v", arg, err)
	}
	if keyPath != "" {
		cfg.Auth.KeyFiles = append([]string{keyPath}, cfg.Auth.KeyFiles...)
	}
	t.keyPath, t.title, t.session = keyPath, title, session
	t.dial, t.target = cfg, cfg.Target
	return nil
}

// fresh is the state of t before it connects; mu is held.
func (t *tab) fresh() TabState {
	return TabState{ID: t.id, Title: t.title, Target: t.target.String(), SessionID: t.session, State: StateClosed}
}

// Retarget points an open tab at what req names (another address, user,
// key or jump host, or a saved session) and connects it again. The
// current connection is closed first, its internet session before it. If
// req is not valid the tab is left as it was.
func (m *Manager) Retarget(id string, req ConnectRequest) (TabState, error) {
	t, err := m.get(id)
	if err != nil {
		return TabState{}, err
	}
	probe := &tab{m: m, id: id}
	if err := m.aim(probe, req); err != nil {
		return TabState{}, err
	}
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return TabState{}, fmt.Errorf("tab %q không tồn tại", id)
	}
	t.gen++ // the attempt or connection running now stops reporting
	gen := t.gen
	cancel, sh, c := t.cancel, t.shell, t.client
	t.cancel, t.shell, t.client = nil, nil, nil
	t.keyPath, t.title, t.session = probe.keyPath, probe.title, probe.session
	t.dial, t.target = probe.dial, probe.target
	t.state = t.fresh()
	t.mu.Unlock()
	t.setState(gen, func(*TabState) {}) // the new title, before connecting
	if cancel != nil {
		cancel()
	}
	m.prompts.cancelTab(id)
	t.flow.reset()
	go func() {
		t.stopTunnels() // they were the other server's
		t.stopInternet()
		if sh != nil {
			sh.Close()
		}
		if c != nil {
			c.Close()
		}
		t.start(0, 0)
	}()
	return t.snapshot(), nil
}

func (m *Manager) resolver() sshhost.Resolver {
	return sshhost.Resolver{ConfigPath: m.opts.SSHConfig, KeyDir: m.opts.KeyDir, UseAgent: m.opts.UseAgent}
}

// cloneChain copies a config and its jump hosts, so each connection
// attempt fills in its own.
func cloneChain(c sshx.Config) sshx.Config {
	c.Auth.KeyFiles = slices.Clone(c.Auth.KeyFiles)
	if c.Jump != nil {
		j := cloneChain(*c.Jump)
		c.Jump = &j
	}
	return c
}

func (m *Manager) get(id string) (*tab, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tabs[id]
	if t == nil {
		return nil, fmt.Errorf("tab %q không tồn tại", id)
	}
	return t, nil
}

// Reconnect restarts a closed or failed tab.
func (m *Manager) Reconnect(id string, cols, rows int) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.start(cols, rows)
	return nil
}

// Write sends keystrokes to a tab's shell. Enter on a closed tab reconnects.
func (m *Manager) Write(id, data string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	sh, st := t.shell, t.state.State
	t.mu.Unlock()
	if sh == nil {
		if (st == StateClosed || st == StateFailed) && strings.ContainsAny(data, "\r\n") {
			t.start(0, 0)
		}
		return nil
	}
	if _, err := io.WriteString(sh.Stdin, data); err != nil {
		return nil // the shell is going away; the tab state will say so
	}
	return nil
}

// Resize records the terminal size and forwards it to the shell.
func (m *Manager) Resize(id string, cols, rows int) error {
	if cols < 1 || rows < 1 || cols > 1000 || rows > 1000 {
		return fmt.Errorf("kích thước terminal không hợp lệ: %dx%d", cols, rows)
	}
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	t.cols, t.rows = cols, rows
	sh := t.shell
	t.mu.Unlock()
	if sh != nil {
		_ = sh.Resize(cols, rows)
	}
	return nil
}

// Ack tells the manager the UI has rendered n bytes of a tab's output.
func (m *Manager) Ack(id string, n int) {
	if t, err := m.get(id); err == nil && n > 0 {
		t.flow.ack(n)
	}
}

// Close ends a tab: aborts connecting, ends its internet session (the
// guard puts the server back), closes the shell and connection, and
// withdraws its pending prompts. It returns at once; the rest runs in the
// background.
func (m *Manager) Close(id string) error {
	m.close(id)
	return nil
}

// close is Close, returning a channel closed once the connection is gone.
func (m *Manager) close(id string) <-chan struct{} {
	done := make(chan struct{})
	m.mu.Lock()
	t := m.tabs[id]
	delete(m.tabs, id)
	m.mu.Unlock()
	if t == nil {
		close(done)
		return done
	}
	t.mu.Lock()
	t.closed = true
	cancel, sh, c := t.cancel, t.shell, t.client
	t.shell, t.client = nil, nil
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	t.flow.reset()
	m.prompts.cancelTab(id)
	go func() {
		defer close(done)
		t.stopTunnels()
		t.stopInternet()
		if sh != nil {
			sh.Close()
		}
		if c != nil {
			c.Close()
		}
	}()
	return done
}

// CloseAll closes every tab and waits (a bounded time) until their
// internet sessions have ended and their connections are closed.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.tabs))
	for id := range m.tabs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var dones []<-chan struct{}
	for _, id := range ids {
		dones = append(dones, m.close(id))
	}
	limit := time.After(m.opts.Uplink.stopWait() + 2*time.Second)
	for _, d := range dones {
		select {
		case <-d:
		case <-limit:
			return
		}
	}
}

// InternetActive counts tabs whose internet session is on or starting.
func (m *Manager) InternetActive() int {
	m.mu.Lock()
	tabs := make([]*tab, 0, len(m.tabs))
	for _, t := range m.tabs {
		tabs = append(tabs, t)
	}
	m.mu.Unlock()
	n := 0
	for _, t := range tabs {
		if t.snapshot().Internet.State != NetOff {
			n++
		}
	}
	return n
}

// Active counts tabs that are connecting or connected.
func (m *Manager) Active() int {
	m.mu.Lock()
	tabs := make([]*tab, 0, len(m.tabs))
	for _, t := range m.tabs {
		tabs = append(tabs, t)
	}
	m.mu.Unlock()
	n := 0
	for _, t := range tabs {
		if s := t.snapshot().State; s == StateConnecting || s == StateConnected {
			n++
		}
	}
	return n
}

// AnswerPrompt delivers the person's answer to a prompt.
func (m *Manager) AnswerPrompt(id string, ok bool, values []string) error {
	return m.prompts.answer(id, ok, values)
}

func (t *tab) snapshot() TabState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

// start begins a connection attempt unless one is already running.
func (t *tab) start(cols, rows int) {
	t.mu.Lock()
	if t.closed || t.state.State == StateConnecting || t.state.State == StateConnected {
		t.mu.Unlock()
		return
	}
	if cols > 0 && rows > 0 {
		t.cols, t.rows = cols, rows
	}
	t.gen++
	gen := t.gen
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.state.State = StateConnecting // claim the tab before the goroutine runs
	t.state.Message = ""
	t.mu.Unlock()
	t.flow.reset()
	go t.run(ctx, cancel, gen)
}

// current reports whether gen is still the live attempt of an open tab.
func (t *tab) current(gen int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return !t.closed && t.gen == gen
}

func (t *tab) run(ctx context.Context, cancel context.CancelFunc, gen int) {
	defer cancel()
	t.setState(gen, func(s *TabState) {
		s.State, s.Message, s.HostKey, s.ServerVersion, s.ConnectedAt = StateConnecting, "", "", "", 0
		s.Internet = InternetState{}
	})
	cfg := cloneChain(t.dial)
	var via []string
	for c := cfg.Jump; c != nil; c = c.Jump {
		via = append([]string{c.Target.String()}, via...)
	}
	start := fmt.Sprintf("Đang kết nối tới %s", t.target)
	if len(via) > 0 {
		start += " qua " + strings.Join(via, " → ")
	}
	t.print(gen, dim(start+" …")+"\r\n")

	prompter := &tabPrompter{p: t.m.prompts, tabID: t.id}
	sshhost.Each(&cfg, func(c *sshx.Config) {
		c.HostKeys, c.Prompter, c.ClientVersion = t.m.opts.HostKeys, prompter, t.m.opts.ClientVersion
		if t.m.opts.DialConfig != nil {
			t.m.opts.DialConfig(c)
		}
	})

	client, err := sshx.Dial(ctx, cfg)
	if err != nil {
		t.fail(gen, err)
		return
	}
	t.mu.Lock()
	cols, rows := t.cols, t.rows
	t.mu.Unlock()
	sh, err := client.OpenShell(TermType, cols, rows)
	if err != nil {
		client.Close()
		t.fail(gen, err)
		return
	}
	if !t.attach(gen, client, sh) {
		sh.Close()
		client.Close()
		return
	}
	hostKey := ""
	if client.HostKey != nil {
		hostKey = client.HostKey.Type() + " " + ssh.FingerprintSHA256(client.HostKey)
	}
	t.setState(gen, func(s *TabState) {
		s.State, s.Message = StateConnected, ""
		s.HostKey, s.ServerVersion = hostKey, string(client.ServerVersion())
		s.ConnectedAt = time.Now().UnixMilli()
	})

	var wg sync.WaitGroup
	wg.Go(func() { t.pump(gen, sh.Stdout) })
	wg.Go(func() { t.pump(gen, sh.Stderr) })
	wg.Wait()
	werr := sh.Wait()
	// The guard puts the server back before the connection goes.
	t.stopInternet()
	client.Close()
	t.detach(gen)

	msg := exitMessage(werr)
	t.print(gen, "\r\n"+dim("["+msg+" — nhấn Enter để kết nối lại]")+"\r\n")
	t.setState(gen, func(s *TabState) { s.State, s.Message = StateClosed, msg })
}

func (t *tab) attach(gen int, c *sshx.Client, sh *sshx.Shell) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed || t.gen != gen {
		return false
	}
	t.client, t.shell = c, sh
	return true
}

func (t *tab) detach(gen int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.gen == gen {
		t.client, t.shell = nil, nil
	}
}

func (t *tab) fail(gen int, err error) {
	msg := describeError(err, t.target)
	t.print(gen, red(strings.ReplaceAll(msg, "\n", "\r\n"))+"\r\n"+dim("[Nhấn Enter để thử lại]")+"\r\n")
	first, _, _ := strings.Cut(msg, "\n")
	t.setState(gen, func(s *TabState) { s.State, s.Message = StateFailed, first })
}

func (t *tab) setState(gen int, f func(*TabState)) {
	t.mu.Lock()
	if t.closed || t.gen != gen {
		t.mu.Unlock()
		return
	}
	f(&t.state)
	s := t.state
	// Emit in the order the changes were made: taking emitMu before
	// letting go of mu stops a later change overtaking this one.
	t.emitMu.Lock()
	t.mu.Unlock()
	t.m.opts.Emitter.Emit(EventTabState, s)
	t.emitMu.Unlock()
}

// Output batching (pump): a reader goroutine queues what the shell sends
// while an event is on its way to the UI; the next event carries all of it,
// up to pumpBatch bytes. A busy shell then costs a few large events instead
// of one per read (each one a call into the UI thread and an xterm write),
// and nothing waits for more data, so a lone echo still goes out at once.
const (
	pumpRead  = 32 << 10
	pumpQueue = 16 // reads queued; then the reader blocks and SSH slows the server
	pumpBatch = 64 << 10
)

// pump forwards r to the UI until r ends; whatever was read is sent before
// it returns.
func (t *tab) pump(gen int, r io.Reader) {
	ch := make(chan []byte, pumpQueue)
	go func() {
		defer close(ch)
		buf := make([]byte, pumpRead)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				ch <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	for b := range ch {
	more:
		for len(b) < pumpBatch {
			select {
			case c, ok := <-ch:
				if !ok {
					break more
				}
				b = append(b, c...)
			default:
				break more
			}
		}
		t.emitData(gen, b)
	}
}

func (t *tab) print(gen int, s string) { t.emitData(gen, []byte(s)) }

func (t *tab) emitData(gen int, b []byte) {
	t.flow.wait(t.m.opts.FlowLimit, t.m.opts.FlowWait)
	if !t.current(gen) {
		return
	}
	t.flow.add(len(b))
	t.m.opts.Emitter.Emit(EventTermData, t.id, base64.StdEncoding.EncodeToString(b))
}

// flow tracks output the UI has not acknowledged yet.
type flow struct {
	mu      sync.Mutex
	unacked int
	wake    chan struct{} // closed (and replaced) on every ack or reset
}

func (f *flow) signal() {
	if f.wake != nil {
		close(f.wake)
	}
	f.wake = make(chan struct{})
}

func (f *flow) add(n int) {
	f.mu.Lock()
	f.unacked += n
	f.mu.Unlock()
}

func (f *flow) ack(n int) {
	f.mu.Lock()
	f.unacked = max(0, f.unacked-n)
	f.signal()
	f.mu.Unlock()
}

func (f *flow) reset() {
	f.mu.Lock()
	f.unacked = 0
	f.signal()
	f.mu.Unlock()
}

func (f *flow) pending() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unacked
}

// wait blocks while more than limit bytes are unacknowledged, up to max.
// The bound keeps a UI that stopped acking from freezing the shell forever.
func (f *flow) wait(limit int, max time.Duration) {
	deadline := time.Now().Add(max)
	for {
		f.mu.Lock()
		if f.unacked <= limit {
			f.mu.Unlock()
			return
		}
		if f.wake == nil {
			f.wake = make(chan struct{})
		}
		ch := f.wake
		f.mu.Unlock()
		left := time.Until(deadline)
		if left <= 0 {
			return
		}
		timer := time.NewTimer(left)
		select {
		case <-ch:
			timer.Stop()
		case <-timer.C:
			return
		}
	}
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func dim(s string) string { return "\x1b[38;5;245m" + s + "\x1b[0m" }
func red(s string) string { return "\x1b[38;5;203m" + s + "\x1b[0m" }
