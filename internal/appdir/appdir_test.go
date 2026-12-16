package appdir

import (
	"os"
	"path/filepath"
	"testing"
)

func write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAdoptMovesTheOldFolder(t *testing.T) {
	root := t.TempDir()
	old, dir := filepath.Join(root, oldName), filepath.Join(root, "lawops")
	write(t, filepath.Join(old, "sessions.json"), "servers")
	write(t, filepath.Join(old, "known_hosts"), "keys")
	adopt(old, dir)
	if read(t, filepath.Join(dir, "sessions.json")) != "servers" || read(t, filepath.Join(dir, "known_hosts")) != "keys" {
		t.Fatal("data not carried over")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("old folder still there:", err)
	}
}

func TestAdoptKeepsAnExistingFolder(t *testing.T) {
	root := t.TempDir()
	old, dir := filepath.Join(root, oldName), filepath.Join(root, "lawops")
	write(t, filepath.Join(old, "sessions.json"), "old")
	write(t, filepath.Join(dir, "sessions.json"), "new")
	adopt(old, dir)
	if read(t, filepath.Join(dir, "sessions.json")) != "new" || read(t, filepath.Join(old, "sessions.json")) != "old" {
		t.Fatal("an existing data folder was touched")
	}
}

func TestAdoptWithoutAnOldFolder(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "lawops")
	adopt(filepath.Join(root, oldName), dir)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("created a data folder from nothing:", err)
	}
}
