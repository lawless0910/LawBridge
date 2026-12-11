package main

import (
	"io/fs"
	"regexp"
	"testing"
)

func TestClientVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.0":        "SSH-2.0-LawBridge_v0.1.0",
		"929a8d3-dirty": "SSH-2.0-LawBridge_929a8d3_dirty",
		"v1 beta\r\n":   "SSH-2.0-LawBridge_v1_beta__",
		"phiên-bản":     "SSH-2.0-LawBridge_phi_n_b_n",
	} {
		if got := clientVersion(in); got != want {
			t.Errorf("clientVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

// Every file index.html loads must be embedded, or the window stays blank.
func TestFrontendIsEmbedded(t *testing.T) {
	front, err := fs.Sub(assets, "frontend")
	if err != nil {
		t.Fatal(err)
	}
	html, err := fs.ReadFile(front, "index.html")
	if err != nil {
		t.Fatal(err)
	}
	refs := regexp.MustCompile(`(?:src|href)="([^"#][^"]*)"`).FindAllStringSubmatch(string(html), -1)
	if len(refs) < 5 {
		t.Fatalf("found only %d references in index.html", len(refs))
	}
	for _, m := range refs {
		if _, err := fs.Stat(front, m[1]); err != nil {
			t.Errorf("index.html loads %s, which is not embedded: %v", m[1], err)
		}
	}
}
