package audit

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func readEvents(t *testing.T, path string) []Event {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e Event
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			t.Fatalf("bad line %q: %v", sc.Text(), err)
		}
		out = append(out, e)
	}
	return out
}

func TestWriteAndMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "audit.jsonl")
	w, err := Open(path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 12, 11, 1, 2, 3, 0, time.UTC)
	w.Log(Event{TS: ts, Host: "node1", SessionID: "0123456789abcdef", Event: Request,
		Method: "CONNECT", Target: "pypi.org:443", ResolvedIP: "151.101.0.223", BytesUp: 10, BytesDown: 20, DurationMS: 5})
	w.Log(Event{Event: Deny, Target: "example.com:443", Reason: "not_allowlisted"})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	evs := readEvents(t, path)
	if len(evs) != 2 {
		t.Fatalf("got %d events", len(evs))
	}
	if evs[0].TS != ts || evs[0].Target != "pypi.org:443" || evs[0].BytesDown != 20 {
		t.Errorf("event 0 = %+v", evs[0])
	}
	if evs[1].TS.IsZero() || evs[1].Reason != "not_allowlisted" {
		t.Errorf("event 1 = %+v", evs[1])
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("mode = %o, want 600", st.Mode().Perm())
		}
	}
}

func TestOmitsEmptyFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	w, err := Open(path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Log(Event{Event: SessionEnd})
	w.Close()
	b, _ := os.ReadFile(path)
	if strings.Contains(string(b), "bytes_up") || strings.Contains(string(b), "target") {
		t.Errorf("empty fields not omitted: %s", b)
	}
}

func TestRotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.jsonl")
	w, err := Open(path, 300, 2)
	if err != nil {
		t.Fatal(err)
	}
	var errs []error
	w.OnError = func(err error) { errs = append(errs, err) }
	for i := 0; i < 20; i++ {
		w.Log(Event{Event: Request, Target: strings.Repeat("x", 50)})
	}
	w.Close()
	if len(errs) > 0 {
		t.Fatalf("write errors: %v", errs)
	}
	for _, p := range []string{path, path + ".1", path + ".2"} {
		st, err := os.Stat(p)
		if err != nil {
			t.Fatalf("missing %s: %v", p, err)
		}
		if st.Size() > 300 {
			t.Errorf("%s is %d bytes, over limit", p, st.Size())
		}
		readEvents(t, p) // every file must hold whole lines
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Errorf("%s.3 should not exist (maxFiles=2)", path)
	}
}

func TestConcurrentLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	w, err := Open(path, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Go(func() { w.Log(Event{Event: Request, Target: "pypi.org:443"}) })
	}
	wg.Wait()
	w.Close()
	if n := len(readEvents(t, path)); n != 50 {
		t.Fatalf("got %d events, want 50", n)
	}
}

func TestLogAfterClose(t *testing.T) {
	w, err := Open(filepath.Join(t.TempDir(), "a.jsonl"), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	called := false
	w.OnError = func(error) { called = true }
	w.Log(Event{Event: Request}) // must not panic
	if !called {
		t.Error("OnError not called after Close")
	}
}
