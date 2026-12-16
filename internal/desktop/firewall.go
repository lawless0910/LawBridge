package desktop

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawOps/internal/firewall"
)

// The firewall tool, on the tab's root shell like the other tools. A
// change is planned here (the UI sends back only the plan's ID), checked
// against the firewall as it is right before it runs, and runs under a
// rollback: the server restores its firewall by itself after
// fwRollbackSeconds unless FwKeep confirms that the app still reaches it.

const fwRollbackSeconds = 60

type fwRun struct {
	mu    sync.Mutex
	state *firewall.State
	plan  *fwPlanned
	// pending is a change that ran and waits for FwKeep or FwRevert.
	pending *fwPending
}

type fwPlanned struct {
	id      string
	change  firewall.Change
	plan    firewall.Plan
	version string
}

type fwPending struct {
	dir      string
	plan     firewall.Plan
	deadline time.Time
}

// One per tab, kept apart from the tab itself.
var fwRuns sync.Map // *tab -> *fwRun

func (t *tab) fw() *fwRun {
	v, _ := fwRuns.LoadOrStore(t, &fwRun{})
	return v.(*fwRun)
}

// FwView is the firewall as the UI shows it.
type FwView struct {
	firewall.State
	// Pending: a change ran and the server rolls it back at Deadline
	// (Unix ms) unless kept.
	PendingDir string `json:"pending_dir,omitempty"`
	Deadline   int64  `json:"deadline,omitempty"`
}

// FwPlan is a planned change for the UI to show.
type FwPlan struct {
	ID string `json:"id"`
	firewall.Plan
	Seconds int `json:"seconds"` // the rollback's deadline
}

// FwApplied is how running a change went.
type FwApplied struct {
	View   FwView `json:"view"`
	Output string `json:"output"`
	// Lost: the app no longer reaches the server after the change. The
	// server rolls it back by itself at the deadline.
	Lost bool `json:"lost"`
}

func (t *tab) fwRead() (*firewall.State, error) {
	r, err := t.toolShellConn()
	if err != nil {
		return nil, err
	}
	out, err := t.svcRun(2*time.Minute, firewall.GatherScript)
	if err != nil && !strings.Contains(out, "@@end") {
		if err == errShellLost {
			return nil, err
		}
		return nil, fmt.Errorf("không đọc được tường lửa: %v %s", err, lastLine(out))
	}
	s, err := firewall.Parse(out, r)
	if err != nil {
		return nil, err
	}
	f := t.fw()
	f.mu.Lock()
	f.state = &s
	f.mu.Unlock()
	return &s, nil
}

// toolShellConn opens the root shell if needed and returns the SSH
// connection's $SSH_CONNECTION.
func (t *tab) toolShellConn() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	r, err := t.toolShell(ctx)
	if err != nil {
		return "", err
	}
	return r.sshConn, nil
}

func (f *fwRun) view(s *firewall.State) FwView {
	v := FwView{State: *s}
	if p := f.pending; p != nil {
		v.PendingDir = p.dir
		v.Deadline = p.deadline.UnixMilli()
	} else if s.Pending != "" {
		// Left by an earlier run of the app: it can still be kept or
		// undone; when it ends is not known here.
		v.PendingDir = s.Pending
	}
	if p := f.pending; p != nil && s.Pending != p.dir {
		// The server no longer waits: the watchdog ended it.
		f.pending = nil
		v.PendingDir, v.Deadline = "", 0
	}
	return v
}

// FwOpen opens the firewall tool: sudo (asking for the password if it
// wants one), then the firewall.
func (m *Manager) FwOpen(id string) (FwView, error) {
	t, err := m.get(id)
	if err != nil {
		return FwView{}, err
	}
	t.toolOpen("fw")
	s, err := t.fwRead()
	if err != nil {
		return FwView{}, err
	}
	f := t.fw()
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.view(s), nil
}

// FwPlan works out a change from the firewall FwOpen read. The plan
// replaces any earlier one.
func (m *Manager) FwPlan(id string, c firewall.Change) (FwPlan, error) {
	t, err := m.get(id)
	if err != nil {
		return FwPlan{}, err
	}
	f := t.fw()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state == nil {
		return FwPlan{}, errors.New("hãy mở lại công cụ tường lửa")
	}
	if f.pending != nil || f.state.Pending != "" {
		return FwPlan{}, errors.New("còn một thay đổi đang chờ xác nhận: giữ hoặc hoàn tác nó trước")
	}
	p, err := f.state.Plan(c)
	if err != nil {
		return FwPlan{}, err
	}
	b := make([]byte, 8)
	rand.Read(b)
	f.plan = &fwPlanned{id: hex.EncodeToString(b), change: c, plan: p, version: f.state.Version}
	return FwPlan{ID: f.plan.id, Plan: p, Seconds: fwRollbackSeconds}, nil
}

// FwApply runs plan planID: it reads the firewall again and refuses if
// it changed since the plan, arms the rollback, runs the commands, then
// checks the app still reaches the server on a new session.
func (m *Manager) FwApply(id, planID string) (FwApplied, error) {
	t, err := m.get(id)
	if err != nil {
		return FwApplied{}, err
	}
	f := t.fw()
	f.mu.Lock()
	pl := f.plan
	f.plan = nil // a plan runs once
	f.mu.Unlock()
	if pl == nil || pl.id != planID {
		return FwApplied{}, errors.New("kế hoạch này không còn chạy được: lập lại")
	}
	s, err := t.fwRead()
	if err != nil {
		return FwApplied{}, err
	}
	if s.Version != pl.version {
		f.mu.Lock()
		defer f.mu.Unlock()
		return FwApplied{View: f.view(s)}, errors.New("tường lửa trên server vừa thay đổi so với lúc lập kế hoạch: chưa làm gì, đã tải lại")
	}
	if s.Pending != "" {
		return FwApplied{}, errors.New("còn một thay đổi đang chờ xác nhận trên server")
	}
	p, err := s.Plan(pl.change)
	if err != nil {
		return FwApplied{}, err
	}
	if !slices.Equal(p.Commands, pl.plan.Commands) {
		return FwApplied{}, errors.New("kế hoạch không còn đúng với tường lửa hiện tại: lập lại")
	}

	// Arm, then run.
	out, err := t.svcRun(time.Minute, s.ArmScript(fwRollbackSeconds))
	dir := ""
	for _, l := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "@@armed "); ok {
			dir = v
		}
	}
	if err != nil || !firewall.RollbackDirRE.MatchString(dir) {
		if err == nil {
			err = fmt.Errorf("%s", lastLine(out))
		}
		return FwApplied{}, fmt.Errorf("không đặt được chế độ tự hoàn tác, chưa đổi gì: %v", err)
	}
	deadline := time.Now().Add(fwRollbackSeconds * time.Second)
	f.mu.Lock()
	f.pending = &fwPending{dir: dir, plan: p, deadline: deadline}
	f.mu.Unlock()

	out, err = t.svcRun(2*time.Minute, p.Script())
	res := FwApplied{Output: out}
	if err == errShellLost || errors.Is(err, context.Canceled) {
		res.Lost = true
		return res, nil
	}
	if !strings.Contains(out, "@@done") {
		// A command failed: undo what ran.
		rs, _ := firewall.RevertScript(dir)
		rout, _ := t.svcRun(2*time.Minute, rs)
		f.mu.Lock()
		f.pending = nil
		f.mu.Unlock()
		msg := "một lệnh bị lỗi"
		if err != nil {
			msg = err.Error()
		}
		return FwApplied{Output: out + "\n" + rout}, fmt.Errorf("%s: đã hoàn tác những gì đã chạy", msg)
	}

	// Still reachable? A new session on the same connection needs
	// packets both ways now.
	if !t.fwReachable(15 * time.Second) {
		res.Lost = true
		return res, nil
	}
	s, err = t.fwRead()
	if err != nil {
		res.Lost = err == errShellLost
		if res.Lost {
			return res, nil
		}
		return res, err
	}
	f.mu.Lock()
	res.View = f.view(s)
	f.mu.Unlock()
	return res, nil
}

// fwReachable opens a new session on the tab's connection and runs a
// command: any answer means the server still talks to the app.
func (t *tab) fwReachable(timeout time.Duration) bool {
	t.mu.Lock()
	c := t.client
	t.mu.Unlock()
	if c == nil {
		return false
	}
	done := make(chan bool, 1)
	go func() {
		sess, err := c.NewSession()
		if err != nil {
			done <- false
			return
		}
		defer sess.Close()
		err = sess.Run("true")
		var exit interface{ ExitStatus() int }
		done <- err == nil || errors.As(err, &exit)
	}()
	select {
	case ok := <-done:
		return ok
	case <-time.After(timeout):
		return false
	}
}

// FwKept is how confirming went.
type FwKept struct {
	View     FwView `json:"view"`
	Reverted bool   `json:"reverted"` // too late: the server had rolled it back
	Output   string `json:"output"`
}

// FwKeep confirms the pending change: the server stops its rollback and
// saves the change for boot.
func (m *Manager) FwKeep(id string) (FwKept, error) {
	t, err := m.get(id)
	if err != nil {
		return FwKept{}, err
	}
	f := t.fw()
	f.mu.Lock()
	var dir string
	var plan firewall.Plan
	if f.pending != nil {
		dir, plan = f.pending.dir, f.pending.plan
	} else if f.state != nil {
		dir = f.state.Pending
	}
	f.mu.Unlock()
	if dir == "" {
		return FwKept{}, errors.New("không có thay đổi nào đang chờ xác nhận")
	}
	ks, err := firewall.KeepScript(dir, plan)
	if err != nil {
		return FwKept{}, err
	}
	out, err := t.svcRun(2*time.Minute, ks)
	if err != nil && !strings.Contains(out, "@@") {
		return FwKept{Output: out}, err
	}
	res := FwKept{Output: out, Reverted: strings.Contains(out, "@@reverted")}
	f.mu.Lock()
	f.pending = nil
	f.mu.Unlock()
	s, err := t.fwRead()
	if err != nil {
		return res, err
	}
	f.mu.Lock()
	res.View = f.view(s)
	f.mu.Unlock()
	if !res.Reverted && !strings.Contains(out, "@@done") {
		return res, fmt.Errorf("đã giữ thay đổi nhưng lưu cho lần khởi động sau bị lỗi: %s", lastLine(out))
	}
	return res, nil
}

// FwRevert undoes the pending change now.
func (m *Manager) FwRevert(id string) (FwKept, error) {
	t, err := m.get(id)
	if err != nil {
		return FwKept{}, err
	}
	f := t.fw()
	f.mu.Lock()
	dir := ""
	if f.pending != nil {
		dir = f.pending.dir
	} else if f.state != nil {
		dir = f.state.Pending
	}
	f.mu.Unlock()
	if dir == "" {
		return FwKept{}, errors.New("không có thay đổi nào đang chờ")
	}
	rs, err := firewall.RevertScript(dir)
	if err != nil {
		return FwKept{}, err
	}
	out, err := t.svcRun(2*time.Minute, rs)
	if err != nil && !strings.Contains(out, "@@") {
		return FwKept{Output: out}, err
	}
	f.mu.Lock()
	f.pending = nil
	f.mu.Unlock()
	res := FwKept{Output: out, Reverted: true}
	s, err := t.fwRead()
	if err != nil {
		return res, err
	}
	f.mu.Lock()
	res.View = f.view(s)
	f.mu.Unlock()
	return res, nil
}

// FwClose closes the firewall tool and its root shell. A change still
// waiting is not kept: the server rolls it back at its deadline.
func (m *Manager) FwClose(id string) {
	m.toolClose(id, "fw")
	if t, err := m.get(id); err == nil {
		fwRuns.Delete(t)
	}
}
