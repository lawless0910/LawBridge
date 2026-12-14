package desktop

import (
	"bytes"
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/pkg/sftp"
)

// filesTab connects a tab to a server whose SFTP is an in-memory tree.
func filesTab(t *testing.T) (*Manager, *fakeUI, string) {
	t.Helper()
	h := sftp.InMemHandler()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", SFTP: &h})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, err := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitState(st.ID, StateConnected)
	return m, ui, st.ID
}

func names(l DirListing) []string {
	var n []string
	for _, e := range l.Entries {
		if e.Dir {
			n = append(n, e.Name+"/")
		} else {
			n = append(n, e.Name)
		}
	}
	return n
}

func (u *fakeUI) waitTransfer(id string) Transfer {
	u.t.Helper()
	var x Transfer
	waitFor(u.t, "transfer "+id, func() bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		x = u.xfers[id]
		return x.State != "" && x.State != XferRunning
	})
	return x
}

func TestFilesManage(t *testing.T) {
	m, _, id := filesTab(t)
	home, err := m.ListDir(id, "")
	if err != nil {
		t.Fatal(err)
	}
	if home.Path != "/" || len(home.Entries) != 0 {
		t.Fatalf("home = %+v", home)
	}
	if err := m.MakeDir(id, "/work"); err != nil {
		t.Fatal(err)
	}
	if err := m.MakeDir(id, "/work/b"); err != nil {
		t.Fatal(err)
	}
	if err := m.NewFile(id, "/work/A.txt"); err != nil {
		t.Fatal(err)
	}
	if err := m.NewFile(id, "/work/A.txt"); err == nil {
		t.Error("NewFile over an existing file")
	}
	if err := m.NewFile(id, "/work/c.txt"); err != nil {
		t.Fatal(err)
	}
	l, err := m.ListDir(id, "/work/b/..")
	if err != nil {
		t.Fatal(err)
	}
	if l.Path != "/work" || !slices.Equal(names(l), []string{"b/", "A.txt", "c.txt"}) {
		t.Errorf("listing %s %v: want folders first, then names", l.Path, names(l))
	}
	if e := l.Entries[1]; e.Mode[0] != '-' || e.MTime == 0 {
		t.Errorf("entry %+v", e)
	}
	if err := m.Rename(id, "/work/A.txt", "/work/c.txt"); err == nil {
		t.Error("Rename over an existing file")
	}
	if err := m.Rename(id, "/work/A.txt", "/work/b/a.txt"); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.ListDir(id, "/work/b"); !slices.Equal(names(l), []string{"a.txt"}) {
		t.Errorf("after rename: %v", names(l))
	}
	if err := m.Delete(id, []string{"/work"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.ListDir(id, "/"); len(l.Entries) != 0 {
		t.Errorf("after delete: %v", names(l))
	}
	if err := m.Delete(id, []string{"/"}); err == nil {
		t.Error("deleted /")
	}
	if _, err := m.ListDir(id, "/nope"); err == nil || !strings.Contains(err.Error(), "không tồn tại") {
		t.Errorf("missing folder: %v", err)
	}
}

func TestFilesUploadDownload(t *testing.T) {
	m, ui, id := filesTab(t)
	src := t.TempDir()
	big := make([]byte, 3<<20)
	rand.Read(big)
	os.WriteFile(filepath.Join(src, "big.bin"), big, 0o644)
	os.MkdirAll(filepath.Join(src, "conf", "sub"), 0o755)
	os.WriteFile(filepath.Join(src, "conf", "a.yaml"), []byte("a: 1\n"), 0o644)
	os.WriteFile(filepath.Join(src, "conf", "sub", "b.txt"), []byte("bee"), 0o644)
	m.MakeDir(id, "/up")

	local := []string{filepath.Join(src, "big.bin"), filepath.Join(src, "conf")}
	if c, err := m.UploadConflicts(id, local, "/up"); err != nil || len(c) != 0 {
		t.Fatalf("conflicts before: %v %v", c, err)
	}
	x, err := m.Upload(id, local, "/up")
	if err != nil {
		t.Fatal(err)
	}
	if x.Kind != "upload" || x.Name != "big.bin và 1 mục khác" {
		t.Errorf("transfer %+v", x)
	}
	if x = ui.waitTransfer(x.ID); x.State != XferDone || x.Files != 3 || x.Done != x.Total || x.Total != int64(len(big))+8 {
		t.Fatalf("upload %+v", x)
	}
	if c, _ := m.UploadConflicts(id, local, "/up"); !slices.Equal(c, []string{"big.bin", "conf"}) {
		t.Errorf("conflicts after: %v", c)
	}
	if l, _ := m.ListDir(id, "/up/conf"); !slices.Equal(names(l), []string{"sub/", "a.yaml"}) {
		t.Errorf("uploaded folder: %v", names(l))
	}

	dst := t.TempDir()
	for i, want := range []string{"up", "up (1)"} {
		x, err := m.Download(id, []string{"/up"}, dst)
		if err != nil {
			t.Fatal(err)
		}
		if x = ui.waitTransfer(x.ID); x.State != XferDone || x.Files != 3 {
			t.Fatalf("download %d: %+v", i, x)
		}
		got, _ := os.ReadFile(filepath.Join(dst, want, "big.bin"))
		b, _ := os.ReadFile(filepath.Join(dst, want, "conf", "sub", "b.txt"))
		if !bytes.Equal(got, big) || string(b) != "bee" {
			t.Errorf("download %d into %s: %d bytes, b.txt %q", i, want, len(got), b)
		}
	}
	if _, err := m.Download(id, []string{"/up"}, filepath.Join(dst, "missing")); err == nil {
		t.Error("download into a missing folder")
	}
	x, _ = m.Download(id, []string{"/nope"}, dst)
	if x = ui.waitTransfer(x.ID); x.State != XferFailed || !strings.Contains(x.Message, "/nope") {
		t.Errorf("missing file: %+v", x)
	}
}

func TestFilesNeedAConnection(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"}) // no SFTP
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	if _, err := m.ListDir(st.ID, ""); err == nil || !strings.Contains(err.Error(), "Subsystem sftp") {
		t.Errorf("no SFTP on the server: %v", err)
	}
	m.Write(st.ID, "exit\r")
	ui.waitState(st.ID, StateClosed)
	if _, err := m.ListDir(st.ID, ""); err != errNoTab {
		t.Errorf("closed tab: %v", err)
	}
}

func TestFreeAndSafeNames(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.tar.gz"), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "a.tar (1).gz"), nil, 0o644)
	if got := filepath.Base(freeName(filepath.Join(dir, "a.tar.gz"))); got != "a.tar (2).gz" {
		t.Errorf("freeName = %s", got)
	}
	if got := safeName(`we:ird*na?me<>|"\.txt`); got != "we_ird_na_me_____.txt" {
		t.Errorf("safeName = %s", got)
	}
	if got := baseName("/var/log/"); got != "log" {
		t.Errorf("baseName = %s", got)
	}
}
