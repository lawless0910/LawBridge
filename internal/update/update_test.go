package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for v, want := range map[string]bool{
		"v0.1.0": true, "0.1.0": true, "v1.20.3-4-gabc123-dirty": true, "v2.0.0+x": true,
		"dev": false, "2965678": false, "v1.2": false, "v1.2.3x": false, "": false, "v1..3": false,
	} {
		if _, ok := Parse(v); ok != want {
			t.Errorf("Parse(%q) ok=%v", v, ok)
		}
	}
	if n, _ := Parse("v1.20.3-4-gabc"); n != [3]int{1, 20, 3} {
		t.Fatal(n)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		latest, current string
		want            bool
	}{
		{"0.2.0", "v0.1.0", true},
		{"0.1.1", "0.1.0", true},
		{"1.0.0", "0.9.9", true},
		{"0.10.0", "0.9.0", true},
		{"0.1.0", "v0.1.0", false},
		{"0.1.0", "v0.1.0-3-gabc", false}, // a build after the tag
		{"0.1.0", "0.2.0", false},
		{"0.2.0", "dev", false}, // development builds are never behind
		{"0.2.0", "2965678", false},
		{"junk", "0.1.0", false},
	} {
		if got := Newer(c.latest, c.current); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.latest, c.current, got)
		}
	}
}

// fakeGitHub serves a latest release whose files are setup (the installer)
// and sums (the SHA256SUMS text).
func fakeGitHub(t *testing.T, tag string, setup []byte, sums string) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != userAgent {
			t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
		}
		switch r.URL.Path {
		case "/repos/" + Repo + "/releases/latest":
			dl := srv.URL + "/dl/" + tag + "/"
			json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag, "body": "- New things", "html_url": "https://github.com/" + Repo + "/releases/tag/" + tag,
				"assets": []map[string]any{
					{"name": "LawOps-Setup-" + strings.TrimPrefix(tag, "v") + ".exe", "browser_download_url": dl + "LawOps-Setup-" + strings.TrimPrefix(tag, "v") + ".exe", "size": len(setup)},
					{"name": "SHA256SUMS", "browser_download_url": dl + "SHA256SUMS", "size": len(sums)},
					{"name": "lawops-cli-windows-amd64.exe", "browser_download_url": dl + "lawops-cli-windows-amd64.exe"},
				},
			})
		case "/dl/" + tag + "/SHA256SUMS":
			w.Write([]byte(sums))
		case "/dl/" + tag + "/LawOps-Setup-" + strings.TrimPrefix(tag, "v") + ".exe":
			w.Write(setup)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	oldAPI, oldPrefix := API, DownloadPrefix
	API, DownloadPrefix = srv.URL, srv.URL+"/dl/"
	t.Cleanup(func() { API, DownloadPrefix = oldAPI, oldPrefix })
}

func sum(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestLatestAndDownload(t *testing.T) {
	setup := []byte(strings.Repeat("installer bytes ", 50000))
	sums := "0000000000000000000000000000000000000000000000000000000000000000  LawOps/LawOps.exe\n" +
		sum(setup) + "  LawOps-Setup/LawOps-Setup-0.2.0.exe\n"
	fakeGitHub(t, "v0.2.0", setup, sums)
	c := &Client{}
	r, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if r.Version != "0.2.0" || r.Notes != "- New things" || r.Setup.Name != "LawOps-Setup-0.2.0.exe" || !strings.HasSuffix(r.Page, "/tag/v0.2.0") {
		t.Fatalf("%+v", r)
	}
	dir := t.TempDir()
	var last int64
	p, err := c.Download(context.Background(), r, dir, func(done, total int64) {
		if total != int64(len(setup)) || done < last {
			t.Errorf("progress %d/%d", done, total)
		}
		last = done
	})
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != string(setup) || last != int64(len(setup)) {
		t.Fatal("bad download")
	}
}

func TestDownloadRefusesADamagedInstaller(t *testing.T) {
	setup := []byte("installer")
	fakeGitHub(t, "v0.2.0", setup, sum([]byte("something else"))+"  LawOps-Setup/LawOps-Setup-0.2.0.exe\n")
	c := &Client{}
	r, err := c.Latest(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := c.Download(context.Background(), r, dir, nil); err == nil || !strings.Contains(err.Error(), "damaged") {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatal("left a file behind:", left[0].Name())
	}
}

func TestDownloadNeedsAChecksum(t *testing.T) {
	fakeGitHub(t, "v0.2.0", []byte("x"), sum([]byte("x"))+"  LawOps/LawOps.exe\n")
	c := &Client{}
	r, _ := c.Latest(context.Background())
	if _, err := c.Download(context.Background(), r, t.TempDir(), nil); err == nil || !strings.Contains(err.Error(), "no checksum") {
		t.Fatal(err)
	}
}

func TestDownloadOnlyFromTheRepo(t *testing.T) {
	fakeGitHub(t, "v0.2.0", []byte("x"), sum([]byte("x"))+"  LawOps-Setup-0.2.0.exe\n")
	c := &Client{}
	r, _ := c.Latest(context.Background())
	r.Setup.URL = "https://example.com/LawOps-Setup-0.2.0.exe"
	if _, err := c.Download(context.Background(), r, filepath.Join(t.TempDir(), "d"), nil); err == nil || !strings.Contains(err.Error(), "unexpected download link") {
		t.Fatal(err)
	}
}

func TestLatestRefusesAnOddTag(t *testing.T) {
	fakeGitHub(t, "nightly", []byte("x"), "")
	if _, err := (&Client{}).Latest(context.Background()); err == nil {
		t.Fatal("accepted tag nightly")
	}
}
