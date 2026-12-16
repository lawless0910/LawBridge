package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/store"
	"golang.org/x/crypto/ssh"
)

// The run tool: one command or script on several tabs' servers at once,
// as the login user or through sudo. Each server runs it on a session of
// its own on the tab's connection; stdout and stderr come back together,
// as they would in a terminal. Nothing is installed or written on the
// server.

// Events of a run.
const (
	EventRunOutput = "run:out"  // run ID, tab ID, text
	EventRunEnd    = "run:end"  // run ID, tab ID, RunEnd
	EventRunDone   = "run:done" // run ID: every server has ended
)

// Run limits.
const (
	MaxRunTabs     = 100
	runOutputLimit = 4 << 20 // per server; the rest is counted, not sent
	runFlushEvery  = 100 * time.Millisecond
	runFlushBytes  = 64 << 10
	runDrainWait   = time.Second // output still coming after the script ended
)

// RunRequest starts a run.
type RunRequest struct {
	Tabs   []string `json:"tabs"`
	Script string   `json:"script"`
	Sudo   bool     `json:"sudo"`
}

// RunStarted says which servers a run started on.
type RunStarted struct {
	ID      string      `json:"id"`
	Targets []RunTarget `json:"targets"`
}

// RunTarget is one server of a run.
type RunTarget struct {
	Tab    string `json:"tab"`
	Title  string `json:"title"`
	Target string `json:"target"`
}

// Run end statuses.
const (
	RunOK        = "ok"        // exit code 0
	RunFailed    = "failed"    // non-zero exit code
	RunCancelled = "cancelled" // stopped from the UI
	RunError     = "error"     // could not run or lost the connection
)

// RunEnd is how one server's run ended.
type RunEnd struct {
	Status  string `json:"status"`
	Code    int    `json:"code"`
	Error   string `json:"error,omitempty"`
	MS      int64  `json:"ms"`
	Dropped int64  `json:"dropped,omitempty"` // output bytes past the limit
}

type run struct {
	id     string
	ctx    context.Context
	cancel context.CancelFunc
	sudo   *runSudo

	mu      sync.Mutex
	stops   []func() // ask each server's script to stop
	stopped bool
}

// RunStart starts script on the given tabs' servers. Output and ends
// arrive as events.
func (m *Manager) RunStart(req RunRequest) (RunStarted, error) {
	script := strings.ReplaceAll(req.Script, "\r\n", "\n")
	switch {
	case strings.TrimSpace(script) == "":
		return RunStarted{}, errors.New("chưa nhập lệnh")
	case len(script) > store.MaxScriptBytes:
		return RunStarted{}, fmt.Errorf("lệnh dài quá %d KiB", store.MaxScriptBytes>>10)
	case len(req.Tabs) == 0:
		return RunStarted{}, errors.New("chưa chọn server nào")
	case len(req.Tabs) > MaxRunTabs:
		return RunStarted{}, fmt.Errorf("chỉ chạy được trên tối đa %d server một lần", MaxRunTabs)
	}
	type pick struct {
		t *tab
		c *sshx.Client
	}
	var picks []pick
	seen := map[string]bool{}
	for _, id := range req.Tabs {
		if seen[id] {
			continue
		}
		seen[id] = true
		t, err := m.get(id)
		if err != nil {
			return RunStarted{}, err
		}
		t.mu.Lock()
		c := t.client
		t.mu.Unlock()
		if c == nil {
			return RunStarted{}, fmt.Errorf("%s: %v", t.title, errNoTab)
		}
		picks = append(picks, pick{t, c})
	}

	ctx, cancel := context.WithCancel(context.Background())
	r := &run{id: newID(), ctx: ctx, cancel: cancel}
	if req.Sudo {
		r.sudo = &runSudo{servers: len(picks)}
	}
	started := RunStarted{ID: r.id}
	for _, p := range picks {
		started.Targets = append(started.Targets, RunTarget{Tab: p.t.id, Title: p.t.title, Target: p.t.target.String()})
	}
	m.rmu.Lock()
	m.runs[r.id] = r
	m.rmu.Unlock()

	var wg sync.WaitGroup
	for _, p := range picks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			end := r.one(m, p.t, p.c.Client, script)
			m.opts.Emitter.Emit(EventRunEnd, r.id, p.t.id, end)
		}()
	}
	go func() {
		wg.Wait()
		cancel()
		m.rmu.Lock()
		delete(m.runs, r.id)
		m.rmu.Unlock()
		m.opts.Emitter.Emit(EventRunDone, r.id)
	}()
	return started, nil
}

// RunStop stops a run: the scripts still running are killed on their
// servers, children included.
func (m *Manager) RunStop(id string) {
	m.rmu.Lock()
	r := m.runs[id]
	m.rmu.Unlock()
	if r == nil {
		return
	}
	r.mu.Lock()
	r.stopped = true
	stops := r.stops
	r.stops = nil
	r.mu.Unlock()
	for _, f := range stops {
		f()
	}
	// Servers still waiting for sudo or for the password give up now.
	r.cancel()
}

func (r *run) isStopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.stopped
}

// onStop registers f to stop a server's script, or calls it at once when
// the run is already stopping.
func (r *run) onStop(f func()) {
	r.mu.Lock()
	if !r.stopped {
		r.stops = append(r.stops, f)
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	f()
}

// The commands a run starts. The script is run by bash where there is
// one, else sh, with stderr into stdout.
const (
	runReady = "RUN-READY"
	runShell = `if command -v bash >/dev/null 2>&1; then exec bash -s 2>&1; fi; exec sh -s 2>&1`
	// runUserCmd goes through sh so that a csh or fish login shell does
	// not matter.
	runUserCmd = `sh -c '` + runShell + `'`
	// runSudoCmd: no sudo when already root. LC_ALL=C makes sudo's
	// messages English for sudoFilesError; the script gets the locale
	// back.
	runSudoCmd = `sh -c 'if [ "$(id -u)" = 0 ]; then echo ` + runReady + ` >&2; ` + runShell + `; fi; ` +
		`LC_ALL=C exec sudo -S -p ` + sudoFilesPrompt + ` sh -c "echo ` + runReady + ` >&2; unset LC_ALL; ` + runShell + `"'`
)

// runWrap wraps the person's script for the server's shell. The script
// runs in a background subshell with stdin from /dev/null, so it cannot
// eat what comes after it and nothing waits for input. A watcher reads
// the session's stdin: a line there means stop, and it kills the
// script's whole process tree (TERM, then KILL two seconds later); EOF,
// as when the run ends, means nothing. The shell exits with the script's
// status. Everything is one { } block, parsed before it runs.
func runWrap(script string) string {
	if !strings.HasSuffix(script, "\n") {
		script += "\n"
	}
	return "{\nexec 3<&0\n(\n" + script + ") </dev/null 3<&- &\n" + `_rp=$!
_rk() { cat /proc/[0-9]*/stat 2>/dev/null | awk -v p="$1" '{ i = $1; sub(/^.*\) /, ""); if ($2 == p) print i }'; }
_rt() { for _c in $(_rk "$1"); do _rt "$_c"; done; echo "$1"; }
( if read _rx; then _ra=$(_rt "$_rp"); kill -TERM $_ra 2>/dev/null; ( sleep 2; kill -KILL $_ra ) >/dev/null 2>&1 & fi ) <&3 3<&- >/dev/null 2>&1 &
_rw=$!
exec 3<&-
wait "$_rp"
_rc=$?
kill "$_rw" 2>/dev/null
exit "$_rc"
}
`
}

// one runs the script on one server and says how it ended.
func (r *run) one(m *Manager, t *tab, c *ssh.Client, script string) RunEnd {
	start := time.Now()
	end := func(e RunEnd) RunEnd {
		e.MS = time.Since(start).Milliseconds()
		if r.isStopped() && e.Status != RunOK && e.Status != RunFailed {
			e.Status, e.Error = RunCancelled, ""
		}
		return e
	}

	var (
		sess   *ssh.Session
		stdin  io.WriteCloser
		stdout io.Reader
	)
	if r.sudo != nil {
		pw := r.sudo.password(r.ctx, m, t)
		s, err := startSudo(r.ctx, c, runSudoCmd, runReady, "", "", pw.ask)
		if err != nil {
			switch {
			case pw.mismatch:
				err = errors.New("sudo từ chối mật khẩu đã nhập (mật khẩu trên server này khác?)")
			case errors.Is(err, errSudoCancelled) || errors.Is(err, context.Canceled):
				return end(RunEnd{Status: RunCancelled, Code: -1})
			}
			return end(RunEnd{Status: RunError, Code: -1, Error: err.Error()})
		}
		pw.done()
		sess, stdin, stdout = s.sess, s.stdin, s.stdout
	} else {
		var err error
		sess, err = c.NewSession()
		if err != nil {
			return end(RunEnd{Status: RunError, Code: -1, Error: errShellLost.Error()})
		}
		var e1, e2 error
		stdin, e1 = sess.StdinPipe()
		stdout, e2 = sess.StdoutPipe()
		if err := errors.Join(e1, e2); err != nil {
			sess.Close()
			return end(RunEnd{Status: RunError, Code: -1, Error: err.Error()})
		}
		sess.Stderr = io.Discard // sh's own complaints before the 2>&1
		if err := sess.Start(runUserCmd); err != nil {
			sess.Close()
			return end(RunEnd{Status: RunError, Code: -1, Error: err.Error()})
		}
	}
	defer sess.Close()

	if _, err := io.WriteString(stdin, runWrap(script)); err != nil {
		return end(RunEnd{Status: RunError, Code: -1, Error: errShellLost.Error()})
	}
	// Closing the tab closes its connection, and with it this session.
	r.onStop(func() { io.WriteString(stdin, "\n") })

	out := &runOutput{emit: func(s string) { m.opts.Emitter.Emit(EventRunOutput, r.id, t.id, s) }}
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		out.pump(stdout)
	}()
	err := sess.Wait()
	select {
	case <-pumped:
	case <-time.After(runDrainWait): // a background process kept the output open
	}
	sess.Close()
	<-pumped
	stdin.Close()

	e := RunEnd{Dropped: out.dropped}
	var exit *ssh.ExitError
	switch {
	case err == nil:
		e.Status = RunOK
	case errors.As(err, &exit):
		e.Status, e.Code = RunFailed, exit.ExitStatus()
		if exit.Signal() != "" {
			e.Error = "dừng bởi tín hiệu " + exit.Signal()
		}
	default:
		e.Status, e.Code, e.Error = RunError, -1, errShellLost.Error()
	}
	return end(e)
}

// runOutput batches a server's output into events: every runFlushEvery,
// whole UTF-8 characters only, up to runOutputLimit.
type runOutput struct {
	emit func(string)

	mu      sync.Mutex
	buf     []byte
	sent    int64
	dropped int64
}

func (o *runOutput) pump(r io.Reader) {
	tick := time.NewTicker(runFlushEvery)
	defer tick.Stop()
	quit := make(chan struct{})
	go func() {
		for {
			select {
			case <-tick.C:
				o.flush(false)
			case <-quit:
				return
			}
		}
	}()
	b := make([]byte, 32<<10)
	for {
		n, err := r.Read(b)
		if n > 0 {
			o.add(b[:n])
		}
		if err != nil {
			break
		}
	}
	close(quit)
	o.flush(true)
}

func (o *runOutput) add(b []byte) {
	o.mu.Lock()
	room := runOutputLimit - o.sent - int64(len(o.buf))
	if room < int64(len(b)) {
		if room < 0 {
			room = 0
		}
		o.dropped += int64(len(b)) - room
		b = b[:room]
	}
	o.buf = append(o.buf, b...)
	full := len(o.buf) >= runFlushBytes
	o.mu.Unlock()
	if full {
		o.flush(false)
	}
}

// flush sends what is buffered; a character cut at the end waits for the
// rest unless this is the last flush.
func (o *runOutput) flush(last bool) {
	o.mu.Lock()
	n := len(o.buf)
	if !last {
		n = completeUTF8(o.buf)
	}
	if n == 0 {
		o.mu.Unlock()
		return
	}
	s := strings.ToValidUTF8(string(o.buf[:n]), "�")
	o.buf = append(o.buf[:0], o.buf[n:]...)
	o.sent += int64(n)
	o.mu.Unlock()
	o.emit(s)
}

// completeUTF8 is how much of b ends on a character boundary.
func completeUTF8(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return len(b)
			}
			return i
		}
	}
	return len(b)
}

// runSudo is the sudo password of one run: asked once, on the first
// server whose sudo wants it, and used for the others. If it is refused
// before any server took it, it is asked again (a typo); once it has
// worked somewhere, a server that refuses it fails on its own. It lives
// only as long as the run.
type runSudo struct {
	servers int

	mu        sync.Mutex
	pw        string
	gen       int  // how many times it was typed
	verified  bool // a server's sudo accepted it
	cancelled bool
}

type runPassword struct {
	s        *runSudo
	ask      func(retry bool) (string, bool)
	used     int  // the gen this server tried, 0 for none
	mismatch bool // refused, and not to be asked again
}

func (s *runSudo) password(ctx context.Context, m *Manager, t *tab) *runPassword {
	p := &runPassword{s: s}
	p.ask = func(retry bool) (string, bool) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case s.cancelled:
			return "", false
		case s.gen > 0 && (!retry || p.used < s.gen):
			p.used = s.gen // first try here, or someone typed it again since
			return s.pw, true
		case retry && s.verified:
			p.mismatch = true
			return "", false
		}
		pr := PromptRequest{
			TabID:   t.id,
			Kind:    PromptSecret,
			Title:   "Mật khẩu sudo",
			Message: "sudo trên " + t.target.String() + " cần mật khẩu của " + t.target.User + ".",
			Note:    "Mật khẩu chỉ dùng cho lượt chạy này, LawBridge không lưu lại.",
			Fields:  []PromptField{{Label: "Mật khẩu sudo", Secret: true}},
			Confirm: "Chạy",
		}
		if s.servers > 1 {
			pr.Note = fmt.Sprintf("Mật khẩu này được dùng cho cả %d server của lượt chạy, rồi bỏ đi; LawBridge không lưu lại. "+
				"Server nào mật khẩu khác sẽ báo lỗi riêng.", s.servers)
		}
		if retry {
			pr.Error = "Mật khẩu không đúng, hãy thử lại."
		}
		a, err := m.prompts.ask(ctx, pr)
		if err != nil || !a.ok || len(a.values) != 1 {
			s.cancelled = true
			return "", false
		}
		s.pw = a.values[0]
		s.gen++
		p.used = s.gen
		return s.pw, true
	}
	return p
}

// done records that sudo started on this server, with the shared
// password if it asked for one.
func (p *runPassword) done() {
	if p.used == 0 {
		return
	}
	p.s.mu.Lock()
	p.s.verified = true
	p.s.mu.Unlock()
}
