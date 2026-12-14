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
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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
