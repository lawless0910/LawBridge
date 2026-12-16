package desktop

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sysinfo"
)

// timeServer answers the hostname and time tool like a root shell: the
// gather script prints its state, and an action script "renames" it.
type timeServer struct {
	mu   sync.Mutex
	name string
	pve  bool
	ran  []string
	rc   string
}

func (s *timeServer) reply(script string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if script == sysinfo.TimeHostScript {
		pve := ""
		if s.pve {
			pve = "yes"
		}
		return fmt.Sprintf("@@init\nsystemd\n@@host\n%s\n@@static\n%s\n@@tz\nUTC\n@@now\n%d\nnow\n@@ntp\nkind=chrony svc=chronyd running=yes\n@@pve\n%s\n@@zones\nUTC\nAsia/Tokyo\n@@end\n",
			s.name, s.name, time.Now().Unix()+120, pve)
	}
	body, ok := strings.CutSuffix(script, "\necho; echo @@rc $?")
	if !ok {
		return "?\n"
	}
	s.ran = append(s.ran, body)
	if strings.Contains(body, "hostnamectl set-hostname") && s.rc == "0" {
		s.name = "app-02"
	}
	return "done\n\n@@rc " + s.rc + "\n"
}

func TestTimeTool(t *testing.T) {
	ts := &timeServer{name: "web01", rc: "0"}
	f := &fakeRootShell{reply: ts.reply}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	info, err := m.TimeOpen(id)
	if err != nil || info.Hostname != "web01" || info.NTPKind != "chrony" || len(info.Zones) != 2 {
		t.Fatalf("%v %+v", err, info)
	}
	if info.Skew < 115 || info.Skew > 125 {
		t.Errorf("skew %d, want about 120", info.Skew)
	}

	r, err := m.TimeAction(id, TimeChange{Action: "hostname", Value: " app-02 "})
	if err != nil || !r.OK || r.Output != "done" || r.State.Hostname != "app-02" {
		t.Fatalf("rename: %v %+v", err, r)
	}
	if !strings.Contains(ts.ran[0], "web01") || !strings.HasPrefix(ts.ran[0], "(\n") {
		t.Errorf("rename script: %s", ts.ran[0])
	}

	before := time.Now().UTC()
	r, err = m.TimeAction(id, TimeChange{Action: "clock"})
	if err != nil || !r.OK {
		t.Fatalf("clock: %v %+v", err, r)
	}
	if last := ts.ran[len(ts.ran)-1]; !strings.Contains(last, before.Format("2006-01-02 15:04")) {
		t.Errorf("clock not set to this computer's time: %s", last)
	}

	ts.mu.Lock()
	ts.rc = "1"
	ts.mu.Unlock()
	r, err = m.TimeAction(id, TimeChange{Action: "servers", Servers: []string{"10.0.0.1"}})
	if err != nil || r.OK {
		t.Errorf("a failed script said OK: %v %+v", err, r)
	}

	n := len(ts.ran)
	for _, bad := range []TimeChange{
		{Action: "hostname", Value: "a;reboot"},
		{Action: "timezone", Value: "../../etc/shadow"},
		{Action: "servers", Servers: []string{"$(id)"}},
		{Action: "rm"},
	} {
		if _, err := m.TimeAction(id, bad); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	ts.mu.Lock()
	ts.pve = true
	ts.mu.Unlock()
	if _, err := m.TimeAction(id, TimeChange{Action: "hostname", Value: "pve2"}); err == nil || !strings.Contains(err.Error(), "Proxmox") {
		t.Errorf("Proxmox rename: %v", err)
	}
	if len(ts.ran) != n {
		t.Errorf("refused changes ran: %q", ts.ran[n:])
	}
	m.TimeClose(id)
}
