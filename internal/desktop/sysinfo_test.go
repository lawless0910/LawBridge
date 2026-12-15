package desktop

import (
	"io"
	"strings"
	"testing"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sysinfo"
)

func TestHealth(t *testing.T) {
	var got string
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: func(e *sshtest.Exec) uint32 {
		if e.Command != "sh -s" {
			return 1
		}
		b, _ := io.ReadAll(e.Stdin)
		got = string(b)
		io.WriteString(e.Stdout, "@@host\nweb01\n@@load\n0.1 0.2 0.3 1/2 3\n@@end\n")
		return 0
	}})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	h, err := m.Health(st.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got != sysinfo.HealthScript || h.Host != "web01" || h.Load[2] != 0.3 {
		t.Fatalf("%+v", h)
	}
	if _, err := m.Health("nope"); err == nil {
		t.Fatal("unknown tab answered")
	}
}

func TestServicesTool(t *testing.T) {
	f := &fakeRootShell{pw: "sudopw"}
	f.reply = func(s string) string {
		switch {
		case s == sysinfo.ServicesScript:
			return "@@init\nsystemd\n@@units\nnginx.service loaded failed failed Web server\n@@files\nnginx.service enabled enabled\n@@end\n"
		case strings.HasSuffix(s, "svc_detail 'nginx.service'\n"):
			return "@@init\nsystemd\n@@show\nId=nginx.service\nActiveState=active\n@@end\n[Service]\n"
		case strings.Contains(s, "svc_act restart 'nginx.service'"):
			return "Job for nginx.service failed.\n\n@@rc 1\n"
		case strings.Contains(s, "svc_textlog 'nginx.service'"):
			return "2026-12-15T08:00:00+0700 web01 nginx[1]: up\n-- cursor: s=1;i=2\n"
		}
		return "?\n"
	}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	asked := 0
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			asked++
			return true, []string{"sudopw"}
		}
		return trustAndPassword("pw")(p)
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	list, err := m.SvcOpen(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Services) != 1 || list.Services[0].Name != "nginx.service" || list.Services[0].Active != "failed" || list.Services[0].Enabled != "enabled" {
		t.Fatalf("%+v", list)
	}
	d, err := m.SvcDetail(id, "nginx.service")
	if err != nil || d.Active != "active" || d.Unit != "[Service]" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := m.SvcDetail(id, "x;reboot.service"); err == nil {
		t.Fatal("bad name ran")
	}
	l, err := m.SvcLog(id, sysinfo.LogQuery{Unit: "nginx.service"})
	if err != nil || len(l.Lines) != 1 || l.Cursor != "s=1;i=2" {
		t.Fatalf("%+v %v", l, err)
	}
	res, err := m.SvcAction(id, "restart", "nginx.service")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || res.Output != "Job for nginx.service failed." || res.Detail.Name != "nginx.service" {
		t.Fatalf("%+v", res)
	}
	if asked != 1 || f.starts != 1 {
		t.Fatalf("asked %d, shells %d", asked, f.starts)
	}
	m.SvcClose(id)
	if _, err := m.SvcOpen(id); err != nil || asked != 2 {
		t.Fatalf("reopen: %v, asked %d", err, asked)
	}
}
