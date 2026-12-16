package desktop

import (
	"bufio"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawOps/internal/netcfg"
	"github.com/lawless0910/LawOps/internal/sshtest"
)

var endRE = regexp.MustCompile(`^\) </dev/null 2>&1; echo; echo (END-[0-9a-f]+) \$\?$`)

// fakeRootShell answers rootShellCmd like sudo and sh would: a password
// prompt (unless pw is ""), then each script gets gather for
// GatherScript and the apply marks for an apply script.
type fakeRootShell struct {
	pw      string
	gather  string
	mu      sync.Mutex
	scripts []string
	starts  int
	reply   func(script string) string // other scripts; nil: "?"
}

func (f *fakeRootShell) exec(e *sshtest.Exec) uint32 {
	if e.Command != rootShellCmd {
		io.WriteString(e.Stderr, "unexpected command")
		return 1
	}
	f.mu.Lock()
	f.starts++
	f.mu.Unlock()
	io.WriteString(e.Stderr, "SSHC 192.168.220.1 54406 192.168.220.140 22\n")
	r := bufio.NewReader(e.Stdin)
	if f.pw != "" {
		for {
			io.WriteString(e.Stderr, sudoFilesPrompt)
			line, err := r.ReadString('\n')
			if err != nil {
				return 1
			}
			if strings.TrimSuffix(line, "\n") == f.pw {
				break
			}
		}
	}
	io.WriteString(e.Stderr, rootReady+"\n")
	var script []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return 0
		}
		line = strings.TrimSuffix(line, "\n")
		m := endRE.FindStringSubmatch(line)
		if m == nil {
			script = append(script, line)
			continue
		}
		s := strings.Join(script[1:], "\n") // after "("
		script = nil
		f.mu.Lock()
		f.scripts = append(f.scripts, s)
		f.mu.Unlock()
		switch {
		case s == netcfg.GatherScript:
			io.WriteString(e.Stdout, f.gather)
		case strings.Contains(s, "setsid sh"):
			io.WriteString(e.Stdout, "Applying\n"+netcfg.MarkOK+"\n")
		case f.reply != nil:
			io.WriteString(e.Stdout, f.reply(s))
		default:
			io.WriteString(e.Stdout, "?\n")
		}
		io.WriteString(e.Stdout, "\n"+m[1]+" 0\n")
	}
}

func TestNetTool(t *testing.T) {
	// Captured on the lab VM; kept out of git (*.out), so a fresh clone
	// skips this test.
	gather, err := os.ReadFile("../netcfg/testdata/ubuntu-lab.out")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("no lab capture (internal/netcfg/testdata/ubuntu-lab.out)")
	}
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRootShell{pw: "sudopw", gather: string(gather)}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	var mu sync.Mutex
	asked := 0
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			mu.Lock()
			asked++
			mu.Unlock()
			return true, []string{"sudopw"}
		}
		return trustAndPassword("pw")(p)
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	info, err := m.NetOpen(id)
	if err != nil {
		t.Fatal(err)
	}
	if info.Backend != netcfg.Netplan || info.SSHIface != "ens37" || len(info.Ifaces) != 1 || info.Ifaces[0].Name != "ens33" {
		t.Fatalf("%+v", info)
	}
	if _, err := m.NetOpen(id); err != nil { // same shell: no second password
		t.Fatal(err)
	}
	if asked != 1 || f.starts != 1 {
		t.Fatalf("asked %d, shells %d", asked, f.starts)
	}

	want := []netcfg.Iface{info.Ifaces[0]}
	want[0].DHCP6 = false
	pv, err := m.NetPreview(id, want)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pv.Text, "- ") || !strings.Contains(pv.Text, "dhcp6") || !strings.Contains(pv.Text, "netplan apply") {
		t.Fatalf("preview:\n%s", pv.Text)
	}
	if _, err := m.NetPreview(id, info.Ifaces); err == nil || !strings.Contains(err.Error(), "không có thay đổi") {
		t.Fatalf("no change: %v", err)
	}

	if _, err := m.NetApply(id, want, "other"); err == nil || !strings.Contains(err.Error(), "vừa thay đổi") {
		t.Fatalf("stale version: %v", err)
	}
	res, err := m.NetApply(id, want, info.Version)
	if err != nil {
		t.Fatal(err)
	}
	if res.Lost || !strings.Contains(res.Output, netcfg.MarkOK) || res.Info.Backend != netcfg.Netplan {
		t.Fatalf("%+v", res)
	}
	f.mu.Lock()
	var applied string
	for _, s := range f.scripts {
		if strings.Contains(s, "setsid sh") {
			applied = s
		}
	}
	f.mu.Unlock()
	if !strings.Contains(applied, "mktemp -d /tmp/netcfg.") {
		t.Fatalf("apply script:\n%s", applied)
	}

	m.NetClose(id)
	if _, err := m.NetOpen(id); err != nil {
		t.Fatal(err)
	}
	if asked != 2 || f.starts != 2 {
		t.Fatalf("after close: asked %d, shells %d", asked, f.starts)
	}
}

func TestNetToolSudoRefused(t *testing.T) {
	f := &fakeRootShell{pw: "sudopw"}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			return false, nil
		}
		return trustAndPassword("pw")(p)
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	if _, err := m.NetOpen(st.ID); err != errSudoCancelled {
		t.Fatalf("cancelled: %v", err)
	}
}

// Tools open at the same time share the root shell: closing one keeps it
// (no second sudo password); closing the last one closes it.
func TestToolsShareTheRootShell(t *testing.T) {
	f := &fakeRootShell{pw: "sudopw"}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	var mu sync.Mutex
	asked := 0
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			mu.Lock()
			asked++
			mu.Unlock()
			return true, []string{"sudopw"}
		}
		return trustAndPassword("pw")(p)
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	tb, err := m.get(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := func(what string) {
		t.Helper()
		if _, err := tb.svcRun(time.Minute, "true"); err != nil {
			t.Fatal(what, err)
		}
	}
	check := func(what string, shells, passwords int) {
		t.Helper()
		f.mu.Lock()
		starts := f.starts
		f.mu.Unlock()
		mu.Lock()
		defer mu.Unlock()
		if starts != shells || asked != passwords {
			t.Fatalf("%s: %d shells, asked %d times", what, starts, asked)
		}
	}
	tb.toolOpen("svc")
	tb.toolOpen("fw")
	run("svc")
	run("fw")
	check("both open", 1, 1)
	m.SvcClose(st.ID)
	run("fw after svc closed")
	check("one closed", 1, 1)
	m.FwClose(st.ID)
	run("after both closed")
	check("both closed", 2, 2)
}
