package main

import (
	"io/fs"
	"regexp"
	"testing"
)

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
