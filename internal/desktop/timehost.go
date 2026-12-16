package desktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/lawless0910/LawOps/internal/sysinfo"
)

// The hostname and time tool, on the root shell like the services tool.
// Every change reads the state again first, so the script is built from
// what the server is now (its name, its NTP service, Proxmox or not).

// TimeInfo is the server's names and time, and how far its clock is from
// this computer's.
type TimeInfo struct {
	sysinfo.TimeHost
	Skew int64 `json:"skew"` // server minus this computer, in seconds
}

func (t *tab) timeRead() (TimeInfo, error) {
	out, err := t.svcRun(time.Minute, sysinfo.TimeHostScript)
	now := time.Now().Unix()
	if err != nil {
		return TimeInfo{}, err
	}
	th, err := sysinfo.ParseTimeHost(out)
	if err != nil {
		return TimeInfo{}, err
	}
	return TimeInfo{TimeHost: th, Skew: th.Now - now}, nil
}

// TimeOpen opens the tool: sudo (asking for the password if it wants
// one), then the state.
func (m *Manager) TimeOpen(id string) (TimeInfo, error) {
	t, err := m.get(id)
	if err != nil {
		return TimeInfo{}, err
	}
	t.toolOpen("time")
	return t.timeRead()
}

// TimeChange is one change: Action is hostname or timezone (Value), ntp
// (On), servers (Servers; none: back to the distribution's), sync, or
// clock (to this computer's time).
type TimeChange struct {
	Action  string   `json:"action"`
	Value   string   `json:"value"`
	On      bool     `json:"on"`
	Servers []string `json:"servers"`
}

// TimeResult is how a change went, and the state after it.
type TimeResult struct {
	OK     bool     `json:"ok"`
	Output string   `json:"output"`
	State  TimeInfo `json:"state"`
}

// TimeAction makes change c, then reads the state again.
func (m *Manager) TimeAction(id string, c TimeChange) (TimeResult, error) {
	t, err := m.get(id)
	if err != nil {
		return TimeResult{}, err
	}
	st, err := t.timeRead()
	if err != nil {
		return TimeResult{}, err
	}
	th := &st.TimeHost
	var script string
	switch c.Action {
	case "hostname":
		script, err = sysinfo.SetHostnameScript(th, strings.TrimSpace(c.Value))
	case "timezone":
		script, err = sysinfo.SetTimezoneScript(strings.TrimSpace(c.Value))
	case "ntp":
		script, err = sysinfo.SetNTPScript(th, c.On)
	case "servers":
		script, err = sysinfo.SetNTPServersScript(th, c.Servers)
	case "sync":
		script, err = sysinfo.SyncNowScript(th)
	case "clock":
		script, err = sysinfo.SetClockScript(th, time.Now())
	default:
		err = fmt.Errorf("không rõ thao tác %q", c.Action)
	}
	if err != nil {
		return TimeResult{}, err
	}
	// The scripts exit on failure: a subshell keeps that from the mark.
	out, err := t.svcRun(2*time.Minute, "(\n"+script+"\n)\necho; echo @@rc $?")
	if err != nil {
		return TimeResult{}, err
	}
	res := TimeResult{}
	if i := strings.LastIndex(out, "@@rc "); i >= 0 {
		res.OK = strings.TrimSpace(out[i+5:]) == "0"
		out = out[:i]
	}
	res.Output = strings.TrimSpace(out)
	if s, err := t.timeRead(); err == nil {
		res.State = s
	} else {
		res.State = st
	}
	return res, nil
}

// TimeClose closes the tool's root shell.
func (m *Manager) TimeClose(id string) { m.toolClose(id, "time") }
