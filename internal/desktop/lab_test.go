//go:build lab

package desktop

// File browser against the lab VM (real OpenSSH sftp-server). Run with
//
//	LAWBRIDGE_LAB=1 [LAWBRIDGE_LAB_SUDO_PASSWORD=…] go test -tags lab -run TestLabFiles ./internal/desktop
//
// It connects to Host "lab" of testenv/ssh_config (the testenv key, the
// pinned host key, no agent) and only touches a fresh folder under /tmp.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/netcfg"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

func TestLabFiles(t *testing.T) {
	if os.Getenv("LAWBRIDGE_LAB") == "" {
		t.Skip("LAWBRIDGE_LAB is not set")
	}
	if os.Getenv("SSH_AUTH_SOCK") != "" {
		t.Fatal("unset SSH_AUTH_SOCK: lab tests never use an agent")
	}
	ui := &fakeUI{t: t, states: map[string][]TabState{}, output: map[string]*strings.Builder{}, autoAck: true}
	m := NewManager(Options{
		Emitter:       ui,
		HostKeys:      sshx.NewHostKeys(filepath.Join("..", "..", "testenv", "known_hosts")),
		SSHConfig:     filepath.Join("..", "..", "testenv", "ssh_config"),
		ClientVersion: "SSH-2.0-Go",
	})
	ui.m = m
	t.Cleanup(m.CloseAll)
	st, err := m.Connect(ConnectRequest{Target: "lab", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	home, err := m.ListDir(id, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("home %s: %d entries", home.Path, len(home.Entries))
	dir := "/tmp/lb-sftp-" + newID()
	if err := m.MakeDir(id, dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Delete(id, []string{dir}) })

	src := t.TempDir()
	data := make([]byte, 24<<20)
	rand.Read(data)
	os.WriteFile(filepath.Join(src, "blob.bin"), data, 0o644)
	start := time.Now()
	x, err := m.Upload(id, []string{filepath.Join(src, "blob.bin")}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if x = ui.waitTransfer(x.ID); x.State != XferDone {
		t.Fatalf("upload %+v", x)
	}
	t.Logf("upload 24 MiB: %v", time.Since(start).Round(time.Millisecond))

	if err := m.Rename(id, dir+"/blob.bin", dir+"/b2.bin"); err != nil {
		t.Fatal(err)
	}
	l, err := m.ListDir(id, dir)
	if err != nil || len(l.Entries) != 1 || l.Entries[0].Name != "b2.bin" || l.Entries[0].Size != int64(len(data)) {
		t.Fatalf("listing %+v %v", l, err)
	}
	if _, err := m.ListDir(id, "/root"); err == nil || !strings.Contains(err.Error(), "không có quyền") {
		t.Errorf("/root as a normal user: %v", err)
	}
	if pw := os.Getenv("LAWBRIDGE_LAB_SUDO_PASSWORD"); pw != "" {
		ui.answer = func(p PromptRequest) (bool, []string) { return true, []string{pw} }
		if err := m.FilesSudo(id); err != nil {
			t.Fatal(err)
		}
		if l, err := m.ListDir(id, "/root"); err != nil || !l.Root {
			t.Fatalf("/root through sudo: %+v %v", l, err)
		}
		if err := m.FilesUser(id); err != nil {
			t.Fatal(err)
		}
		if _, err := m.ListDir(id, "/root"); err == nil {
			t.Error("/root still open after FilesUser")
		}
	}

	dst := t.TempDir()
	start = time.Now()
	x, err = m.Download(id, []string{dir + "/b2.bin"}, dst)
	if err != nil {
		t.Fatal(err)
	}
	if x = ui.waitTransfer(x.ID); x.State != XferDone {
		t.Fatalf("download %+v", x)
	}
	t.Logf("download 24 MiB: %v", time.Since(start).Round(time.Millisecond))
	got, _ := os.ReadFile(filepath.Join(dst, "b2.bin"))
	if !bytes.Equal(got, data) {
		t.Fatalf("downloaded %d bytes, not the same", len(got))
	}

	if err := m.Delete(id, []string{dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ListDir(id, dir); err == nil {
		t.Error("folder still there")
	}
}

// TestLabNet builds a bond of two dummy interfaces, a VLAN on it and a
// bridge through the network tool on the lab VM, changes an address,
// deletes them, and puts the netplan files back as they were. The VM's
// own interface is left alone. Needs LAWBRIDGE_LAB_SUDO_PASSWORD.
func TestLabNet(t *testing.T) {
	if os.Getenv("LAWBRIDGE_LAB") == "" {
		t.Skip("LAWBRIDGE_LAB is not set")
	}
	pw := os.Getenv("LAWBRIDGE_LAB_SUDO_PASSWORD")
	if pw == "" {
		t.Skip("LAWBRIDGE_LAB_SUDO_PASSWORD is not set")
	}
	ui := &fakeUI{t: t, states: map[string][]TabState{}, output: map[string]*strings.Builder{}, autoAck: true}
	ui.answer = func(p PromptRequest) (bool, []string) { return true, []string{pw} }
	m := NewManager(Options{
		Emitter:       ui,
		HostKeys:      sshx.NewHostKeys(filepath.Join("..", "..", "testenv", "known_hosts")),
		SSHConfig:     filepath.Join("..", "..", "testenv", "ssh_config"),
		ClientVersion: "SSH-2.0-Go",
	})
	ui.m = m
	t.Cleanup(m.CloseAll)
	st, err := m.Connect(ConnectRequest{Target: "lab", Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
	id := st.ID
	tb, _ := m.get(id)
	ctx := context.Background()
	root := func(script string) string {
		r, err := tb.toolShell(ctx)
		if err != nil {
			t.Fatal(err)
		}
		out, err := r.Run(ctx, script)
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return out
	}

	info, err := m.NetOpen(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s, %s, ssh on %s", info.OS, info.BackendName, info.SSHIface)
	if info.Backend != netcfg.Netplan {
		t.Skipf("lab VM uses %s", info.Backend)
	}
	tb.toolMu.Lock()
	orig := tb.netSnap.Files
	tb.toolMu.Unlock()
	t.Cleanup(func() {
		var b strings.Builder
		b.WriteString("rm -f /etc/netplan/*.yaml\n")
		for p, f := range orig {
			if strings.HasPrefix(p, "/etc/netplan/") {
				fmt.Fprintf(&b, "printf %%s %s | base64 -d > %s && chmod %s %s\n", base64.StdEncoding.EncodeToString(f.Data), p, f.Mode, p)
			}
		}
		b.WriteString("netplan apply\nfor l in labvl.99 labbr0 labbond0 labdum0 labdum1; do ip link delete $l 2>/dev/null; done\nip -br link\n")
		t.Logf("cleanup:\n%s", root(b.String()))
	})
	root("ip link add labdum0 type dummy && ip link add labdum1 type dummy")
	if info, err = m.NetOpen(id); err != nil {
		t.Fatal(err)
	}
	want := append(slices.Clone(info.Ifaces),
		netcfg.Iface{Name: "labbond0", Kind: netcfg.Bond, Members: []string{"labdum0", "labdum1"}, BondMode: "active-backup", BondMiimon: 100, Addrs: []string{"10.99.0.1/24"}},
		netcfg.Iface{Name: "labvl.99", Kind: netcfg.VLAN, VLANLink: "labbond0", VLANID: 99, Addrs: []string{"10.99.99.1/24"}},
		netcfg.Iface{Name: "labbr0", Kind: netcfg.Bridge, Addrs: []string{"10.98.0.1/24"}, Routes: []netcfg.Route{{To: "10.97.0.0/16", Via: "10.98.0.254", Metric: 7}}},
	)
	pv, err := m.NetPreview(id, want)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("preview:\n%s\nwarnings %q", pv.Text, pv.Warnings)
	res, err := m.NetApply(id, want, info.Version)
	if err != nil {
		t.Fatalf("%v\n%s", err, res.Output)
	}
	links := map[string]netcfg.Link{}
	for _, l := range res.Info.Links {
		links[l.Name] = l
	}
	if b := links["labbond0"]; b.Kind != netcfg.Bond || b.Detail != "active-backup" || !slices.Equal(b.Addrs, []string{"10.99.0.1/24"}) {
		t.Errorf("bond %+v", b)
	}
	if links["labdum0"].Master != "labbond0" || links["labdum1"].Master != "labbond0" {
		t.Errorf("members %+v %+v", links["labdum0"], links["labdum1"])
	}
	if v := links["labvl.99"]; v.Kind != netcfg.VLAN || !slices.Equal(v.Addrs, []string{"10.99.99.1/24"}) {
		t.Errorf("vlan %+v", v)
	}
	if b := links["labbr0"]; b.Kind != netcfg.Bridge || !slices.Equal(b.Addrs, []string{"10.98.0.1/24"}) {
		t.Errorf("bridge %+v", b)
	}
	t.Logf("routes:\n%s", root("ip route show 10.97.0.0/16"))

	// Change an address, then delete what was made.
	want = slices.Clone(res.Info.Ifaces)
	for i := range want {
		if want[i].Name == "labbond0" {
			want[i].Addrs = []string{"10.99.0.2/24"}
		}
	}
	if res, err = m.NetApply(id, want, res.Info.Version); err != nil {
		t.Fatalf("%v\n%s", err, res.Output)
	}
	for _, l := range res.Info.Links {
		if l.Name == "labbond0" && !slices.Equal(l.Addrs, []string{"10.99.0.2/24"}) {
			t.Errorf("bond after edit %+v", l)
		}
	}
	want = slices.DeleteFunc(slices.Clone(res.Info.Ifaces), func(f netcfg.Iface) bool {
		return strings.HasPrefix(f.Name, "labvl") || f.Name == "labbr0" || f.Name == "labbond0"
	})
	if res, err = m.NetApply(id, want, res.Info.Version); err != nil {
		t.Fatalf("%v\n%s", err, res.Output)
	}
	for _, l := range res.Info.Links {
		if l.Name == "labbond0" || l.Name == "labbr0" || l.Name == "labvl.99" {
			t.Errorf("%s still there", l.Name)
		}
	}
	if out := root("ls /tmp | grep -c netcfg || true"); strings.TrimSpace(out) != "0" {
		t.Errorf("left in /tmp: %s", out)
	}
}
