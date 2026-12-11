package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	return New(filepath.Join(t.TempDir(), "lawbridge", "sessions.json"))
}

func TestEmptyStore(t *testing.T) {
	s := newStore(t)
	list, err := s.List()
	if err != nil || list == nil || len(list) != 0 {
		t.Fatalf("List = %v, %v; want empty non-nil", list, err)
	}
}

func TestSaveListGetDelete(t *testing.T) {
	s := newStore(t)
	a, err := s.Save(Session{Name: "zeta", Host: "10.0.0.9", User: "root"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.Port != 22 {
		t.Fatalf("defaults not applied: %+v", a)
	}
	b, err := s.Save(Session{Host: " node1 ", Port: 2222, User: "admin", KeyPath: `C:\keys\id_ed25519`})
	if err != nil {
		t.Fatal(err)
	}
	if b.Name != "admin@node1:2222" || b.Host != "node1" {
		t.Fatalf("name/trim: %+v", b)
	}

	list, _ := s.List()
	if len(list) != 2 || list[0].Name != "admin@node1:2222" || list[1].Name != "zeta" {
		t.Fatalf("List order: %+v", list)
	}

	b.Name = "Node 1"
	if _, err := s.Save(b); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(b.ID)
	if err != nil || got.Name != "Node 1" || got.KeyPath != `C:\keys\id_ed25519` {
		t.Fatalf("Get = %+v, %v", got, err)
	}

	if err := s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get deleted = %v", err)
	}
	if err := s.Delete(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete twice = %v", err)
	}
}

func TestValidation(t *testing.T) {
	s := newStore(t)
	for _, bad := range []Session{
		{Host: "h"}, // no user
		{User: "u"}, // no host
		{User: "u", Host: "h", Port: 70000},
		{User: "u", Host: "bad host"},
		{User: "u", Host: "h", Name: strings.Repeat("x", 101)},
		{ID: "does-not-exist", User: "u", Host: "h"},
	} {
		if _, err := s.Save(bad); err == nil {
			t.Errorf("Save(%+v) accepted", bad)
		}
	}
}

func TestNoSecretsOnDisk(t *testing.T) {
	s := newStore(t)
	if _, err := s.Save(Session{Host: "h", User: "u"}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(s.Path())
	for _, word := range []string{"password", "passphrase", "secret", "token"} {
		if strings.Contains(strings.ToLower(string(data)), word) {
			t.Fatalf("file mentions %q: %s", word, data)
		}
	}
}

func TestCorruptFileIsNotOverwritten(t *testing.T) {
	s := newStore(t)
	os.MkdirAll(filepath.Dir(s.Path()), 0o700)
	os.WriteFile(s.Path(), []byte("{not json"), 0o600)
	if _, err := s.List(); err == nil {
		t.Fatal("List accepted corrupt file")
	}
	if _, err := s.Save(Session{Host: "h", User: "u"}); err == nil {
		t.Fatal("Save overwrote corrupt file")
	}
	data, _ := os.ReadFile(s.Path())
	if string(data) != "{not json" {
		t.Fatalf("file changed: %q", data)
	}
}

func TestNewerVersionRefused(t *testing.T) {
	s := newStore(t)
	os.MkdirAll(filepath.Dir(s.Path()), 0o700)
	os.WriteFile(s.Path(), []byte(`{"version": 99, "sessions": []}`), 0o600)
	if _, err := s.List(); err == nil {
		t.Fatal("accepted a file from a newer version")
	}
}

func TestNoTempFilesLeft(t *testing.T) {
	s := newStore(t)
	for i := 0; i < 3; i++ {
		if _, err := s.Save(Session{Host: "h", User: "u"}); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(s.Path()))
	if len(entries) != 1 {
		t.Fatalf("leftover files: %v", entries)
	}
}
