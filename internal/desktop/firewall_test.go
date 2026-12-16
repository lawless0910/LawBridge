package desktop

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/firewall"
	"github.com/lawless0910/LawBridge/internal/sshtest"
)

// fwServer answers the firewall tool like a root shell on a server with
// ufw on: the gather shows the pending rollback once armed.
type fwServer struct {
	mu      sync.Mutex
	gather  string
	armed   bool
	fail    bool // the change's commands fail
	applied []string
	kept    int
	undone  int
}

const fwDir = "/run/fw-rollback.Ab12Cd"

func (f *fwServer) reply(s string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case s == firewall.GatherScript:
		g := f.gather
		if f.armed {
			g = strings.Replace(g, "@@rollback\n", "@@rollback\npending "+fwDir+"\n", 1)
		}
		return g
	case strings.Contains(s, "@@armed"):
		f.armed = true
		return "@@armed " + fwDir + "\n"
	case strings.Contains(s, "echo @@kept"):
		f.armed = false
		f.kept++
		return "@@kept\n@@done\n"
	case strings.Contains(s, `echo "@@reverted"`):
		f.armed = false
		f.undone++
		return "@@reverted\nufw restored\n"
	case strings.Contains(s, "|| { rc=$?"):
		f.applied = append(f.applied, s)
		if f.fail {
			return "$ ufw ...\nERROR: bad\n@@failed 1\n"
		}
		return "$ ufw ...\nRule added\n@@done\n"
	}
	return "?\n"
}

func TestFirewallTool(t *testing.T) {
	data, err := os.ReadFile("../firewall/testdata/ufw-active.out")
	if err != nil {
		t.Fatal(err)
	}
	fs := &fwServer{gather: strings.ReplaceAll(string(data), "\r", "")}
	f := &fakeRootShell{pw: "sudopw", reply: fs.reply}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			return true, []string{"sudopw"}
		}
		return trustAndPassword("pw")(p)
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	v, err := m.FwOpen(id)
	if err != nil {
		t.Fatal(err)
	}
	if v.Backend != firewall.BackendUFW || !v.Enabled || v.SSHClient != "192.168.220.1" || v.SSHPort != 22 || v.PendingDir != "" {
		t.Fatalf("%+v", v)
	}

	// The connection's own address is never blocked.
	if _, err := m.FwPlan(id, firewall.Change{Op: firewall.OpDenySource, Source: "192.168.220.0/24"}); err == nil || !strings.Contains(err.Error(), "SSH") {
		t.Fatalf("own address: %v", err)
	}
	if _, err := m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "22;reboot"}); err == nil {
		t.Fatal("bad port planned")
	}

	// Plan, apply, keep.
	p, err := m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "8443", Comment: "admin"})
	if err != nil || len(p.ID) != 16 || p.Seconds != 60 || p.Commands[0] != "ufw allow 8443/tcp comment admin" {
		t.Fatalf("%v %+v", err, p)
	}
	if _, err := m.FwApply(id, "nope"); err == nil {
		t.Fatal("unknown plan ran")
	}
	if _, err := m.FwApply(id, p.ID); err == nil {
		t.Fatal("a plan ran after a failed try with another ID") // a plan runs once
	}
	p, _ = m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "8443", Comment: "admin"})
	res, err := m.FwApply(id, p.ID)
	if err != nil || res.Lost {
		t.Fatalf("%v %+v", err, res)
	}
	if res.View.PendingDir != fwDir || res.View.Deadline < time.Now().Add(50*time.Second).UnixMilli() {
		t.Fatalf("pending %q deadline %d", res.View.PendingDir, res.View.Deadline)
	}
	if len(fs.applied) != 1 || !strings.Contains(fs.applied[0], "\nufw allow 8443/tcp comment admin || ") {
		t.Fatalf("%q", fs.applied)
	}
	if _, err := m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "9000"}); err == nil {
		t.Fatal("planned over a pending change")
	}
	k, err := m.FwKeep(id)
	if err != nil || k.Reverted || k.View.PendingDir != "" || fs.kept != 1 {
		t.Fatalf("%v %+v", err, k)
	}

	// Apply, undo now.
	p, _ = m.FwPlan(id, firewall.Change{Op: firewall.OpDenySource, Source: "203.0.113.7"})
	if _, err := m.FwApply(id, p.ID); err != nil {
		t.Fatal(err)
	}
	k, err = m.FwRevert(id)
	if err != nil || !k.Reverted || k.View.PendingDir != "" || fs.undone != 1 {
		t.Fatalf("%v %+v", err, k)
	}

	// A command fails: what ran is undone at once.
	fs.fail = true
	p, _ = m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "9000"})
	if _, err := m.FwApply(id, p.ID); err == nil || !strings.Contains(err.Error(), "hoàn tác") || fs.undone != 2 {
		t.Fatalf("%v undone %d", err, fs.undone)
	}
	fs.fail = false

	// The firewall changed between plan and apply: nothing runs.
	p, _ = m.FwPlan(id, firewall.Change{Op: firewall.OpAllowPort, Ports: "9000"})
	fs.mu.Lock()
	fs.gather = strings.Replace(fs.gather, "ufw allow 22/tcp\n", "ufw allow 22/tcp\nufw allow 25/tcp\n", 1)
	n := len(fs.applied)
	fs.mu.Unlock()
	if _, err := m.FwApply(id, p.ID); err == nil || !strings.Contains(err.Error(), "vừa thay đổi") || len(fs.applied) != n || fs.armed {
		t.Fatalf("stale: %v", err)
	}

	m.FwClose(id)
	if _, err := m.FwKeep(id); err == nil {
		t.Fatal("kept after close")
	}
}
