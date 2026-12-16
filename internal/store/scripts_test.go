package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScripts(t *testing.T) {
	p := filepath.Join(t.TempDir(), "scripts.json")
	s := NewScripts(p)

	list, err := s.List()
	if err != nil || len(list) != 0 || list == nil {
		t.Fatalf("empty store: %v %v", list, err)
	}

	a, err := s.Save(Script{Name: "  uptime ", Body: "uptime\r\nfree -m\r\n"})
	if err != nil {
		t.Fatal(err)
	}
	if a.ID == "" || a.Name != "uptime" || a.Body != "uptime\nfree -m\n" {
		t.Fatalf("saved %+v", a)
	}
	b, err := s.Save(Script{Name: "apt upgrade", Body: "apt-get -y upgrade", Sudo: true})
	if err != nil {
		t.Fatal(err)
	}

	// The same name again replaces the script.
	a2, err := s.Save(Script{Name: "UPTIME", Body: "uptime"})
	if err != nil || a2.ID != a.ID {
		t.Fatalf("resave by name: %+v %v", a2, err)
	}
	// Renaming one onto another's name is refused.
	if _, err := s.Save(Script{ID: b.ID, Name: "uptime", Body: "x"}); err == nil {
		t.Fatal("rename onto an existing name accepted")
	}
	if _, err := s.Save(Script{ID: "nope", Name: "x", Body: "x"}); err != ErrScriptNotFound {
		t.Fatalf("unknown id: %v", err)
	}

	list, _ = s.List()
	if len(list) != 2 || list[0].Name != "apt upgrade" || !list[0].Sudo || list[1].Body != "uptime" {
		t.Fatalf("list %+v", list)
	}

	if err := s.Delete(b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(b.ID); err != ErrScriptNotFound {
		t.Fatalf("delete twice: %v", err)
	}
	list, _ = NewScripts(p).List()
	if len(list) != 1 || list[0].ID != a.ID {
		t.Fatalf("after delete %+v", list)
	}
	ents, _ := os.ReadDir(filepath.Dir(p))
	if len(ents) != 1 {
		t.Fatalf("left temporary files: %v", ents)
	}
}

func TestScriptsInvalid(t *testing.T) {
	s := NewScripts(filepath.Join(t.TempDir(), "scripts.json"))
	for _, in := range []Script{
		{Name: "", Body: "x"},
		{Name: "x", Body: "  \n"},
		{Name: strings.Repeat("n", MaxScriptName+1), Body: "x"},
		{Name: "big", Body: strings.Repeat("x", MaxScriptBytes+1)},
	} {
		if _, err := s.Save(in); err == nil {
			t.Errorf("accepted %q", in.Name)
		}
	}
}

func TestScriptsBadFileKept(t *testing.T) {
	p := filepath.Join(t.TempDir(), "scripts.json")
	os.WriteFile(p, []byte("{nope"), 0o600)
	if _, err := NewScripts(p).Save(Script{Name: "a", Body: "b"}); err == nil {
		t.Fatal("saved over a file it cannot read")
	}
	if b, _ := os.ReadFile(p); string(b) != "{nope" {
		t.Fatal("file changed")
	}
}
