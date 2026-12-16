package desktop

import (
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sysinfo"
)

// diskServer answers the disk tool like a root shell on the lab layout:
// gather is what DiskScript prints; commands answer by their first word.
type diskServer struct {
	mu     sync.Mutex
	gather string
	ran    []string
	codes  map[string]string // command word -> exit code
}

func (d *diskServer) reply(s string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s == sysinfo.DiskScript {
		return d.gather
	}
	cmd, ok := strings.CutSuffix(s, "\necho; echo @@rc $?")
	if !ok {
		return "?\n"
	}
	d.ran = append(d.ran, cmd)
	word, _, _ := strings.Cut(cmd, " ")
	code := d.codes[word]
	if code == "" {
		code = "0"
	}
	out := "done " + word
	if word == "growpart" && code == "1" {
		out = "NOCHANGE: partition 2 could only be grown by 0"
	}
	return out + "\n\n@@rc " + code + "\n"
}

func (d *diskServer) commands() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.ran)
}

func TestDiskTool(t *testing.T) {
	data, err := os.ReadFile("../sysinfo/testdata/disk-ubuntu.txt")
	if err != nil {
		t.Fatal(err)
	}
	ds := &diskServer{gather: string(data), codes: map[string]string{}}
	f := &fakeRootShell{pw: "sudopw", reply: ds.reply}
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

	l, err := m.DiskOpen(id)
	if err != nil || l.VG("datavg") == nil {
		t.Fatalf("%v %+v", err, l)
	}
	p, err := m.DiskPlan(id, "dm-0", 0)
	if err != nil || len(p.Steps) != 4 || len(p.ID) != 16 {
		t.Fatalf("%v %+v", err, p)
	}
	// Steps run in order and only from this plan.
	for _, bad := range []struct {
		plan string
		i    int
	}{{"nope", 0}, {p.ID, 1}, {p.ID, 9}, {p.ID, -1}} {
		if _, err := m.DiskStep(id, bad.plan, bad.i); err == nil {
			t.Fatalf("%+v ran", bad)
		}
	}
	ds.codes["growpart"] = "1" // NOCHANGE: not a failure
	for i := range p.Steps {
		r, err := m.DiskStep(id, p.ID, i)
		if err != nil || !r.OK || r.Last != (i == 3) {
			t.Fatalf("step %d: %+v %v", i, r, err)
		}
	}
	want := []string{"growpart /dev/loop2 2", "pvresize /dev/loop2p2", "lvextend -l +100%FREE datavg/data", "resize2fs /dev/mapper/datavg-data"}
	if got := ds.commands(); !slices.Equal(got, want) {
		t.Fatalf("%q", got)
	}
	if _, err := m.DiskStep(id, p.ID, 0); err == nil {
		t.Fatal("a finished plan ran again")
	}

	// A failed step ends the plan.
	ds.mu.Lock()
	ds.ran, ds.codes = nil, map[string]string{"lvextend": "5"}
	ds.mu.Unlock()
	p, _ = m.DiskPlan(id, "dm-0", 50)
	r, err := m.DiskStep(id, p.ID, 0)
	if err != nil || r.OK || !r.Last || r.Output != "done lvextend" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := m.DiskStep(id, p.ID, 1); err == nil {
		t.Fatal("ran past a failure")
	}

	// The layout changed between the plan and the run: nothing runs.
	p, _ = m.DiskPlan(id, "dm-0", 0)
	grown, _ := os.ReadFile("../sysinfo/testdata/disk-ubuntu-grown.txt")
	ds.mu.Lock()
	ds.gather, ds.ran = string(grown), nil
	ds.mu.Unlock()
	if _, err := m.DiskStep(id, p.ID, 0); err == nil || !strings.Contains(err.Error(), "vừa thay đổi") {
		t.Fatal(err)
	}
	if got := ds.commands(); len(got) != 0 {
		t.Fatalf("ran %q", got)
	}

	// Rescan runs the loop device's command and reads again.
	if _, err := m.DiskRescan(id, "loop2"); err != nil {
		t.Fatal(err)
	}
	if got := ds.commands(); !slices.Equal(got, []string{"losetup -c /dev/loop2"}) {
		t.Fatalf("%q", got)
	}
	if _, err := m.DiskRescan(id, "dm-0"); err == nil {
		t.Fatal("an LV rescanned")
	}
	if _, err := m.DiskPlan(id, "x;reboot", 0); err == nil {
		t.Fatal("bad name planned")
	}

	m.DiskClose(id)
	if _, err := m.DiskStep(id, p.ID, 0); err == nil {
		t.Fatal("a plan ran after close")
	}
	if f.starts != 1 {
		t.Fatalf("%d root shells", f.starts)
	}
}
