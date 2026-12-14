package desktop

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"io"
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

// fakeSudo answers sftpServerCmd like sudo would: it asks for a password
// (unless pw is ""), up to three times, then serves SFTP from h.
func fakeSudo(pw string, h sftp.Handlers) func(e *sshtest.Exec) uint32 {
	return func(e *sshtest.Exec) uint32 {
		if e.Command != sftpServerCmd {
			io.WriteString(e.Stderr, "unexpected command")
			return 1
		}
		if pw != "" {
			r := bufio.NewReader(e.Stdin)
			for try := 0; ; try++ {
				if try == 3 {
					io.WriteString(e.Stderr, "sudo: 3 incorrect password attempts\n")
					return 1
				}
				io.WriteString(e.Stderr, sudoFilesPrompt)
				line, err := r.ReadString('\n')
				if err != nil {
					return 1
				}
				if strings.TrimSuffix(line, "\n") == pw {
					break
				}
				io.WriteString(e.Stderr, "Sorry, try again.\n")
			}
			e.Stdin = r
		}
		io.WriteString(e.Stderr, sftpReady+"\n")
		srv := sftp.NewRequestServer(struct {
			io.Reader
			io.Writer
			io.Closer
		}{e.Stdin, e.Stdout, io.NopCloser(nil)}, h)
		srv.Serve()
		return 0
	}
}

func TestFilesSudo(t *testing.T) {
	user := sftp.InMemHandler()
	root := sftp.InMemHandler()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", SFTP: &user, Exec: fakeSudo("sudopw", root)})
	m, ui, _ := setup(t, srv)
	answers := []string{"wrong", "sudopw"}
	ui.answer = func(p PromptRequest) (bool, []string) {
		switch {
		case p.Kind == PromptHostKey:
			return true, nil
		case p.Title == "Mật khẩu sudo":
			a := answers[0]
			answers = answers[1:]
			return true, []string{a}
		}
		return true, []string{"pw"}
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	m.MakeDir(id, "/mine")
	if l, err := m.ListDir(id, "/"); err != nil || l.Root || !slices.Equal(names(l), []string{"mine/"}) {
		t.Fatalf("as the user: %+v %v", l, err)
	}
	if err := m.FilesSudo(id); err != nil {
		t.Fatal(err)
	}
	if len(answers) != 0 {
		t.Errorf("sudo password asked %d times, want 2 (one wrong)", 2-len(answers))
	}
	if err := m.MakeDir(id, "/etc-like"); err != nil {
		t.Fatal(err)
	}
	l, err := m.ListDir(id, "/")
	if err != nil || !l.Root || !slices.Equal(names(l), []string{"etc-like/"}) {
		t.Fatalf("as root: %+v %v", l, err)
	}
	if err := m.FilesSudo(id); err != nil { // already root: no new prompt
		t.Fatal(err)
	}
	if err := m.FilesUser(id); err != nil {
		t.Fatal(err)
	}
	if l, _ := m.ListDir(id, "/"); l.Root || !slices.Equal(names(l), []string{"mine/"}) {
		t.Errorf("back as the user: %+v", l)
	}
}

func TestFilesSudoWithoutPassword(t *testing.T) {
	user, root := sftp.InMemHandler(), sftp.InMemHandler()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", SFTP: &user, Exec: fakeSudo("", root)})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	n := len(ui.prompts)
	if err := m.FilesSudo(st.ID); err != nil {
		t.Fatal(err)
	}
	if len(ui.prompts) != n {
		t.Error("asked for a password sudo did not want")
	}
	if l, err := m.ListDir(st.ID, "/"); err != nil || !l.Root {
		t.Errorf("listing %+v %v", l, err)
	}
}

func TestFilesSudoRefused(t *testing.T) {
	user, root := sftp.InMemHandler(), sftp.InMemHandler()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", SFTP: &user, Exec: fakeSudo("sudopw", root)})
	m, ui, _ := setup(t, srv)
	ui.answer = func(p PromptRequest) (bool, []string) {
		if p.Title == "Mật khẩu sudo" {
			return true, []string{"nope"}
		}
		return true, []string{"pw"}
	}
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	if err := m.FilesSudo(st.ID); err == nil || !strings.Contains(err.Error(), "sai mật khẩu") {
		t.Errorf("three wrong passwords: %v", err)
	}
	ui.answer = func(p PromptRequest) (bool, []string) { return false, nil }
	if err := m.FilesSudo(st.ID); err != errSudoCancelled {
		t.Errorf("cancelled: %v", err)
	}
	if l, err := m.ListDir(st.ID, "/"); err != nil || l.Root {
		t.Errorf("still the user after a refusal: %+v %v", l, err)
	}
	for _, out := range []string{"lawless is not in the sudoers file.", "sudo: sorry, you must have a tty to run sudo"} {
		if err := sudoFilesError(out); strings.Contains(err.Error(), out) {
			t.Errorf("%q not worded: %v", out, err)
		}
	}
}
