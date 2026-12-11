package desktop

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/config"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/store"
	"github.com/lawless0910/LawBridge/internal/uplink"
	"github.com/lawless0910/LawBridge/internal/uplink/uplinktest"
)

type resolver map[string]netip.Addr

func (r resolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if a, ok := r[host]; ok {
		return []netip.Addr{a}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
}

func echo(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() { io.Copy(c, c); c.Close() }()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// tunnel is a tool on the server going through the proxy.
func tunnel(port int, token string, upstream int) error {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+strconv.Itoa(port), 5*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	auth := base64.StdEncoding.EncodeToString([]byte("lawbridge:" + token))
	fmt.Fprintf(c, "CONNECT upstream.test:%d HTTP/1.1\r\nHost: upstream.test\r\nProxy-Authorization: Basic %s\r\n\r\n", upstream, auth)
	br := bufio.NewReader(c)
	status, err := br.ReadString('\n')
	if err != nil || !strings.Contains(status, " 200 ") {
		return fmt.Errorf("proxy: %q %v", status, err)
	}
	for {
		l, err := br.ReadString('\n')
		if err != nil {
			return err
		}
		if l == "\r\n" {
			break
		}
	}
	fmt.Fprint(c, "ping\n")
	if got, err := br.ReadString('\n'); got != "ping\n" {
		return fmt.Errorf("echo %q %v", got, err)
	}
	return nil
}

type netEnv struct {
	m     *Manager
	ui    *fakeUI
	host  *uplinktest.Host
	srv   *sshtest.Server
	tab   string
	audit *recorder
}

type recorder struct{ evs chan audit.Event }

func (r *recorder) Log(e audit.Event) {
	select {
	case r.evs <- e:
	default:
	}
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// netSetup connects one tab to a fake server whose guard is (or is not)
// installed, with the Internet button enabled.
func netSetup(t *testing.T, host *uplinktest.Host) *netEnv {
	t.Helper()
	upstream := echo(t)
	host.Probe = func(port int, token string) error { return tunnel(port, token, upstream) }
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: host.Exec})
	dir := t.TempDir()
	ui := &fakeUI{t: t, states: map[string][]TabState{}, output: map[string]*strings.Builder{}, autoAck: true}
	rec := &recorder{evs: make(chan audit.Event, 100)}
	m := NewManager(Options{
		Emitter:       ui,
		Store:         store.New(filepath.Join(dir, "sessions.json")),
		HostKeys:      sshx.NewHostKeys(filepath.Join(dir, "known_hosts")),
		ClientVersion: "SSH-2.0-LawBridge_test",
		Uplink: &UplinkOptions{
			Config: func() (*config.Config, error) { return config.Default(), nil },
			Audit:  rec,
			Adjust: func(o *uplink.Options) {
				pol, err := policy.New([]policy.Rule{{Pattern: "upstream.test", Ports: []int{upstream}}}, []string{"127.0.0.1/32"})
				if err != nil {
					t.Error(err)
				}
				o.Policy = pol
				o.Resolver = resolver{"upstream.test": netip.MustParseAddr("127.0.0.1")}
				o.Heartbeat = 20 * time.Millisecond
				o.NextPort = func() int { return freePort(t) }
			},
		},
	})
	ui.m = m
	t.Cleanup(m.CloseAll)
	ui.answer = func(p PromptRequest) (bool, []string) {
		switch p.Kind {
		case PromptHostKey, PromptConfirm:
			return true, nil
		}
		if p.Title == "Mật khẩu sudo" {
			return true, []string{"sudopw"}
		}
		return true, []string{"pw"}
	}
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
	return &netEnv{m: m, ui: ui, host: host, srv: srv, tab: st.ID, audit: rec}
}

func (e *netEnv) waitNet(state string) TabState {
	e.ui.t.Helper()
	waitFor(e.ui.t, "internet state "+strconv.Quote(state), func() bool { return e.ui.last(e.tab).Internet.State == state })
	return e.ui.last(e.tab)
}

func TestInternetInstallsGuardThenTurnsOnAndOff(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{SudoPassword: "sudopw"})
	if err := e.m.InternetOn(e.tab); err != nil {
		t.Fatal(err)
	}
	st := e.waitNet(NetOn)
	if strings.Join(st.Internet.Applied, ",") != "firewall,shell,apt" || st.Internet.Until < time.Now().Add(7*time.Hour).UnixMilli() {
		t.Errorf("internet state %+v", st.Internet)
	}
	if strings.Join(st.Internet.Domains, ",") != "*.archive.ubuntu.com,archive.ubuntu.com,ports.ubuntu.com,security.ubuntu.com" {
		t.Errorf("domains %v", st.Internet.Domains)
	}
	if !e.host.IsInstalled() {
		t.Fatal("guard not installed")
	}
	kinds := strings.Join(e.ui.promptKinds(), ",")
	if kinds != "hostkey,secret,confirm,secret" {
		t.Errorf("prompts %s (want host key, login, install, sudo)", kinds)
	}
	e.ui.waitOutput(e.tab, "[Internet] Đã bật")
	e.ui.waitOutput(e.tab, "[lawbridge] apt: apt without sudo")
	e.ui.waitOutput(e.tab, ". /etc/profile.d/zz-lawbridge.sh")
	if e.m.InternetActive() != 1 {
		t.Errorf("InternetActive = %d", e.m.InternetActive())
	}
	// A second click while on does nothing.
	if err := e.m.InternetOn(e.tab); err != nil {
		t.Fatal(err)
	}

	if err := e.m.InternetOff(e.tab); err != nil {
		t.Fatal(err)
	}
	e.waitNet(NetOff)
	e.ui.waitOutput(e.tab, "Server đã trở về như trước khi bật.")
	e.ui.waitOutput(e.tab, "unset http_proxy https_proxy")
	if sessions, stops, _ := e.host.Counts(); sessions != 1 || stops != 1 {
		t.Errorf("sessions=%d stops=%d", sessions, stops)
	}
	// The shell is untouched.
	e.m.Write(e.tab, "hello\r")
	e.ui.waitOutput(e.tab, "you said: hello")

	// On again: the guard is installed now, so no more prompts.
	if err := e.m.InternetOn(e.tab); err != nil {
		t.Fatal(err)
	}
	e.waitNet(NetOn)
	if got := strings.Join(e.ui.promptKinds(), ","); got != kinds {
		t.Errorf("prompts after the second start: %s", got)
	}
}

func TestInternetStopsWhenTabCloses(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{Installed: true})
	e.m.InternetOn(e.tab)
	e.waitNet(NetOn)
	if got := strings.Join(e.ui.promptKinds(), ","); got != "hostkey,secret" {
		t.Errorf("prompts %s: an installed guard needs none", got)
	}
	<-e.m.close(e.tab)
	if _, stops, _ := e.host.Counts(); stops != 1 {
		t.Errorf("the guard got no stop before the connection closed (stops=%d)", stops)
	}
}

func TestInternetStopsWhenShellExits(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{Installed: true})
	e.m.InternetOn(e.tab)
	e.waitNet(NetOn)
	e.m.Write(e.tab, "exit\r")
	e.ui.waitState(e.tab, StateClosed)
	if _, stops, _ := e.host.Counts(); stops != 1 {
		t.Errorf("stops=%d", stops)
	}
	if st := e.ui.last(e.tab); st.Internet.State != NetOff {
		t.Errorf("internet still %q on a closed tab", st.Internet.State)
	}
}

func TestInternetCancelInstall(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{})
	e.ui.answer = func(p PromptRequest) (bool, []string) { return p.Kind != PromptConfirm, nil }
	e.m.InternetOn(e.tab)
	e.ui.waitOutput(e.tab, "Đã huỷ bật Internet.")
	e.waitNet(NetOff)
	if e.host.IsInstalled() {
		t.Error("installed although cancelled")
	}
}

func TestInternetConnectionLost(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{Installed: true})
	e.m.InternetOn(e.tab)
	e.waitNet(NetOn)
	e.srv.DropConnections()
	e.ui.waitState(e.tab, StateClosed)
	e.waitNet(NetOff)
	e.ui.waitOutput(e.tab, "[Internet] Đã tắt")
}

func TestInternetNeedsConnectedTab(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{Installed: true})
	e.m.Write(e.tab, "exit\r")
	e.ui.waitState(e.tab, StateClosed)
	if err := e.m.InternetOn(e.tab); err == nil {
		t.Error("InternetOn on a closed tab")
	}
	m := NewManager(Options{Emitter: e.ui})
	if err := m.InternetOn("x"); err == nil || !strings.Contains(err.Error(), "không bật") {
		t.Errorf("without UplinkOptions: %v", err)
	}
}

func TestUninstallGuard(t *testing.T) {
	e := netSetup(t, &uplinktest.Host{Installed: true})
	e.m.InternetOn(e.tab)
	e.waitNet(NetOn)
	if err := e.m.UninstallGuard(e.tab); err == nil {
		t.Error("uninstall while the internet is on")
	}
	e.m.InternetOff(e.tab)
	e.waitNet(NetOff)
	if err := e.m.UninstallGuard(e.tab); err != nil {
		t.Fatal(err)
	}
	e.ui.waitOutput(e.tab, "Đã gỡ lawbridge-guard")
	if e.host.IsInstalled() {
		t.Error("still installed")
	}
}

func TestApplyFor(t *testing.T) {
	for os, want := range map[string]string{
		"ID=ubuntu\nID_LIKE=debian\n": "shell,apt",
		"ID=debian\n":                 "shell,apt",
		"ID=rocky\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=9.4\n": "shell,dnf",
		"ID=centos\nID_LIKE=\"rhel fedora\"\nVERSION_ID=7\n":         "shell,yum",
		"ID=ol\nVERSION_ID=8.9\n":                                    "shell,dnf",
		"ID=alpine\n":                                                "shell",
	} {
		if got := strings.Join(applyFor(config.ParseOSRelease(os)), ","); got != want {
			t.Errorf("%q: %s, want %s", os, got, want)
		}
	}
}
