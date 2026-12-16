package desktop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lawless0910/LawOps/internal/sysinfo"
)

// The health overview and the services tool. The overview runs as the
// logged-in user on a session of its own; the services tool runs on the
// root shell, like the network tool.

// userRun runs script with sh on a new session of the tab's connection
// and returns what it printed.
func (t *tab) userRun(ctx context.Context, script string) (string, error) {
	t.mu.Lock()
	c := t.client
	t.mu.Unlock()
	if c == nil {
		return "", errNoTab
	}
	sess, err := c.NewSession()
	if err != nil {
		return "", errShellLost
	}
	defer sess.Close()
	sess.Stdin = strings.NewReader(script)
	stop := context.AfterFunc(ctx, func() { sess.Close() })
	defer stop()
	out, err := sess.CombinedOutput("sh -s")
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return string(out), err
}

// Health reads the server's state at a glance.
func (m *Manager) Health(id string) (sysinfo.Health, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.Health{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := t.userRun(ctx, sysinfo.HealthScript)
	if errors.Is(err, context.DeadlineExceeded) {
		return sysinfo.Health{}, errors.New("server không trả lời sau 30 giây")
	}
	if err != nil && !strings.Contains(out, "@@end") {
		if out == "" {
			return sysinfo.Health{}, err
		}
		return sysinfo.Health{}, fmt.Errorf("%v: %s", err, lastLine(out))
	}
	return sysinfo.ParseHealth(out)
}

// svcRun runs script on the root shell. A script that printed but ended
// with an error still answers; what it printed tells.
func (t *tab) svcRun(timeout time.Duration, script string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	r, err := t.toolShell(ctx)
	if err != nil {
		return "", err
	}
	out, err := r.Run(ctx, script)
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return out, fmt.Errorf("server không trả lời sau %v", timeout)
	case err == errShellLost || errors.Is(err, context.Canceled):
		return out, err
	}
	return out, nil
}

// SvcOpen opens the services tool: sudo (asking for the password if it
// wants one), then the list.
func (m *Manager) SvcOpen(id string) (sysinfo.ServiceList, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.ServiceList{}, err
	}
	t.toolOpen("svc")
	out, err := t.svcRun(3*time.Minute, sysinfo.ServicesScript)
	if err != nil {
		return sysinfo.ServiceList{}, err
	}
	return sysinfo.ParseServices(out)
}

// SvcDetail shows one service.
func (m *Manager) SvcDetail(id, unit string) (sysinfo.Detail, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.Detail{}, err
	}
	script, err := sysinfo.DetailScript(unit)
	if err != nil {
		return sysinfo.Detail{}, err
	}
	out, err := t.svcRun(time.Minute, script)
	if err != nil {
		return sysinfo.Detail{}, err
	}
	return sysinfo.ParseDetail(out)
}

// SvcLog reads a service's journal.
func (m *Manager) SvcLog(id string, q sysinfo.LogQuery) (sysinfo.Log, error) {
	t, err := m.get(id)
	if err != nil {
		return sysinfo.Log{}, err
	}
	script, err := sysinfo.LogScript(q)
	if err != nil {
		return sysinfo.Log{}, err
	}
	out, err := t.svcRun(time.Minute, script)
	if err != nil {
		return sysinfo.Log{}, err
	}
	return sysinfo.ParseLog(out), nil
}

// SvcResult is what an action did.
type SvcResult struct {
	OK     bool           `json:"ok"`
	Output string         `json:"output"` // what systemctl said
	Detail sysinfo.Detail `json:"detail"` // the service after it
}

// SvcAction starts, stops, restarts, reloads, enables or disables a
// service, then shows it again.
func (m *Manager) SvcAction(id, action, unit string) (SvcResult, error) {
	t, err := m.get(id)
	if err != nil {
		return SvcResult{}, err
	}
	script, err := sysinfo.ActionScript(action, unit)
	if err != nil {
		return SvcResult{}, err
	}
	// The marks tell a failed systemctl from a lost shell.
	out, err := t.svcRun(2*time.Minute, script+"\necho; echo @@rc $?")
	if err != nil {
		return SvcResult{}, err
	}
	res := SvcResult{}
	if i := strings.LastIndex(out, "@@rc "); i >= 0 {
		res.OK = strings.TrimSpace(out[i+5:]) == "0"
		out = out[:i]
	}
	res.Output = strings.TrimSpace(out)
	if d, err := m.SvcDetail(id, unit); err == nil {
		res.Detail = d
	}
	return res, nil
}

// SvcClose closes the services tool's root shell.
func (m *Manager) SvcClose(id string) { m.toolClose(id, "svc") }
