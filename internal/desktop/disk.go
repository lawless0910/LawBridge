package desktop

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/lawless0910/LawOps/internal/sysinfo"
)

// The disk tool, on the root shell like the services tool. It only grows
// things (sysinfo/disk_plan.go). DiskPlan keeps the plan it showed and
// DiskStep runs that plan's steps, one per call and in order, so the
// dialog can show each as it ends; nothing else runs.

// diskRun is the plan the disk tool last showed, and how far it ran.
type diskRun struct {
	plan sysinfo.GrowPlan
	next int  // the step to run next
	done bool // finished, failed or stale
}

func (t *tab) diskRead() (sysinfo.DiskLayout, error) {
	out, err := t.svcRun(2*time.Minute, sysinfo.DiskScript)
	if err != nil {
		return sysinfo.DiskLayout{}, err
	}
	return sysinfo.ParseDisks(out)
}

// diskExec runs a step's command and returns what it printed and its
// exit code.
func (t *tab) diskExec(s sysinfo.Step) (string, int, error) {
	timeout := 5 * time.Minute
	if s.Kind == "growfs" {
		timeout = 30 * time.Minute // online resize of a big filesystem
	}
	out, err := t.svcRun(timeout, s.Cmd+"\necho; echo @@rc $?")
	if err != nil {
		return out, -1, err
	}
	i := strings.LastIndex(out, "@@rc ")
	if i < 0 {
		return out, -1, fmt.Errorf("không rõ lệnh chạy xong chưa: %s", lastLine(out))
	}
	code, err := strconv.Atoi(strings.TrimSpace(out[i+5:]))
	if err != nil {
		return out, -1, fmt.Errorf("không rõ lệnh chạy xong chưa: %s", lastLine(out))
	}
	return strings.TrimSpace(out[:i]), code, nil
}

// DiskOpen opens the disk tool: sudo (asking for the password if it
// wants one), then the layout.
func (m *Manager) DiskOpen(id string) (sysinfo.DiskLayout, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.DiskLayout{}, err
	}
	t.toolOpen("disk")
	return t.diskRead()
}

// DiskRescan rereads the size of disk name, after it grew in the
// hypervisor ("" looks for new disks), and reads the layout again.
func (m *Manager) DiskRescan(id, name string) (sysinfo.DiskLayout, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.DiskLayout{}, err
	}
	l, err := t.diskRead()
	if err != nil {
		return l, err
	}
	s, err := sysinfo.RescanStep(&l, name)
	if err != nil {
		return l, err
	}
	out, code, err := t.diskExec(s)
	if err != nil {
		return l, err
	}
	if code != 0 {
		return l, fmt.Errorf("không đọc lại được: %s", lastLine(out))
	}
	time.Sleep(time.Second) // the kernel tells the size a moment later
	return t.diskRead()
}

// DiskPlan reads the layout again and works out growing target (a block
// device name) by addMiB, or as far as it goes for 0. The plan replaces
// any earlier one.
func (m *Manager) DiskPlan(id, target string, addMiB int64) (sysinfo.GrowPlan, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.GrowPlan{}, err
	}
	if addMiB < 0 || addMiB > 1<<40 {
		return sysinfo.GrowPlan{}, errors.New("dung lượng thêm không hợp lệ")
	}
	l, err := t.diskRead()
	if err != nil {
		return sysinfo.GrowPlan{}, err
	}
	p, err := sysinfo.PlanGrow(&l, target, addMiB<<20)
	if err != nil {
		return p, err
	}
	b := make([]byte, 8)
	rand.Read(b)
	p.ID = hex.EncodeToString(b)
	t.diskMu.Lock()
	t.disk = &diskRun{plan: p}
	t.diskMu.Unlock()
	return p, nil
}

// DiskStepResult is how a step went.
type DiskStepResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Last   bool   `json:"last"` // the plan is over: finished or stopped
}

// DiskStep runs step i of plan planID: the step after the last one run.
// The first checks the layout is still the one planned for; a failed
// step ends the plan.
func (m *Manager) DiskStep(id, planID string, i int) (DiskStepResult, error) {
	t, err := m.get(id)
	if err != nil {
		return DiskStepResult{}, err
	}
	t.diskMu.Lock()
	defer t.diskMu.Unlock()
	r := t.disk
	if r == nil || r.plan.ID != planID || r.done || i != r.next || i >= len(r.plan.Steps) {
		return DiskStepResult{}, errors.New("kế hoạch này không còn chạy được: lập lại kế hoạch")
	}
	if i == 0 {
		l, err := t.diskRead()
		if err != nil {
			return DiskStepResult{}, err
		}
		if l.Version != r.plan.Version {
			r.done = true
			return DiskStepResult{}, errors.New("ổ đĩa trên server vừa thay đổi so với lúc lập kế hoạch: chưa chạy gì, lập lại kế hoạch")
		}
	}
	s := r.plan.Steps[i]
	out, code, err := t.diskExec(s)
	r.next++
	if err != nil {
		r.done = true
		return DiskStepResult{Output: out, Last: true}, err
	}
	ok := code == 0
	if s.Kind == "growpart" && code == 1 && strings.Contains(out, "NOCHANGE") {
		ok = true // nothing to grow: the rest may still have room
	}
	res := DiskStepResult{OK: ok, Output: out}
	if !ok && res.Output == "" {
		res.Output = fmt.Sprintf("lệnh dừng với mã %d", code)
	}
	if !ok || r.next == len(r.plan.Steps) {
		r.done = true
		res.Last = true
	}
	return res, nil
}

// DiskClose closes the disk tool and its root shell.
func (m *Manager) DiskClose(id string) {
	m.toolClose(id, "disk") // first: a running step ends with the shell, if no other tool uses it
	if t, err := m.get(id); err == nil {
		t.diskMu.Lock()
		t.disk = nil
		t.diskMu.Unlock()
	}
}
