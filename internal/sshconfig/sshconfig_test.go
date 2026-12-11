package sshconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func parse(t *testing.T, text string) *Config {
	t.Helper()
	c, err := Parse(strings.NewReader(text), filepath.Join(t.TempDir(), "config"))
	if err != nil {
		t.Fatal(err)
	}
	c.HomeDir, c.LocalUser = "/home/me", "me"
	return c
}

func TestLookup(t *testing.T) {
	c := parse(t, `
# comment
Host bastion
    HostName 203.0.113.7
    User jump
    Port 2222
    IdentityFile ~/.ssh/jump_key

Host db-* !db-test
  HostName %h.internal.example
  User=postgres
  ProxyJump bastion

Host web1 web2
	HostName "10.0.0.5"
	ProxyJump admin@bastion:2200,other
	ProxyCommand none

Host *
	User = everyone
	Port 22
	IdentityFile ~/.ssh/id_ed25519
	IdentityFile "/keys/%r@%h:%p"
`)
	for _, tc := range []struct {
		alias string
		want  Host
	}{
		{"bastion", Host{Alias: "bastion", HostName: "203.0.113.7", User: "jump", Port: 2222,
			IdentityFiles: []string{"~/.ssh/jump_key", "~/.ssh/id_ed25519", "/keys/%r@%h:%p"}}},
		{"db-main", Host{Alias: "db-main", HostName: "db-main.internal.example", User: "postgres", Port: 22,
			IdentityFiles: []string{"~/.ssh/id_ed25519", "/keys/%r@%h:%p"}, ProxyJump: []string{"bastion"}}},
		{"db-test", Host{Alias: "db-test", HostName: "db-test", User: "everyone", Port: 22,
			IdentityFiles: []string{"~/.ssh/id_ed25519", "/keys/%r@%h:%p"}}},
		{"WEB2", Host{Alias: "WEB2", HostName: "10.0.0.5", User: "everyone", Port: 22,
			IdentityFiles: []string{"~/.ssh/id_ed25519", "/keys/%r@%h:%p"}, ProxyJump: []string{"admin@bastion:2200", "other"}}},
	} {
		got := c.Lookup(tc.alias)
		if !equalHost(got, tc.want) {
			t.Errorf("%s:\n got %+v\nwant %+v", tc.alias, got, tc.want)
		}
	}

	h := c.Lookup("db-main")
	files := c.IdentityFiles(h, "postgres", 22)
	want := []string{filepath.Join("/home/me", ".ssh/id_ed25519"), "/keys/postgres@db-main.internal.example:22"}
	if !slices.Equal(files, want) {
		t.Errorf("identity files %q, want %q", files, want)
	}
}

func equalHost(a, b Host) bool {
	return a.Alias == b.Alias && a.HostName == b.HostName && a.User == b.User && a.Port == b.Port &&
		slices.Equal(a.IdentityFiles, b.IdentityFiles) && slices.Equal(a.ProxyJump, b.ProxyJump) &&
		slices.Equal(a.Unsupported, b.Unsupported)
}

func TestFirstValueWins(t *testing.T) {
	c := parse(t, "Host a\n  User first\nHost *\n  User second\nHost a\n  User third\n")
	if u := c.Lookup("a").User; u != "first" {
		t.Errorf("user %q", u)
	}
	if u := c.Lookup("b").User; u != "second" {
		t.Errorf("user %q", u)
	}
}

func TestNoneAndUnsupported(t *testing.T) {
	c := parse(t, "Host a\n  ProxyJump none\n  ProxyCommand ssh -W %h:%p gw\nHost *\n  ProxyJump gw\n")
	h := c.Lookup("a")
	if len(h.ProxyJump) != 0 || !slices.Equal(h.Unsupported, []string{"ProxyCommand"}) {
		t.Errorf("%+v", h)
	}
	if h := c.Lookup("b"); !slices.Equal(h.ProxyJump, []string{"gw"}) {
		t.Errorf("%+v", h)
	}
}

func TestMatch(t *testing.T) {
	c := parse(t, `
Host short
  HostName short.example.com
Match host *.example.com user me
  Port 2201
Match originalhost other
  Port 2202
Match exec "true"
  Port 2203
Match all
  User fallback
`)
	if h := c.Lookup("short"); h.Port != 2201 || h.User != "fallback" {
		t.Errorf("short: %+v", h)
	}
	if h := c.Lookup("other"); h.Port != 2202 {
		t.Errorf("other: %+v", h)
	}
	if h := c.Lookup("third"); h.Port != 0 {
		t.Errorf("Match exec applied: %+v", h)
	}
}

func TestInclude(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("conf.d/10-a", "Host a\n  HostName a.example\n")
	write("conf.d/20-b", "User from-b\n") // inherits the including block
	write("config", "Include conf.d/10-*\nHost b\n  Include conf.d/20-*\n")
	c, err := Load(filepath.Join(dir, "config"))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Lookup("a"); h.HostName != "a.example" || h.User != "" {
		t.Errorf("a: %+v", h)
	}
	if h := c.Lookup("b"); h.User != "from-b" {
		t.Errorf("b: %+v", h)
	}

	write("loop", "Include loop\n")
	if _, err := Load(filepath.Join(dir, "loop")); err == nil {
		t.Error("include loop accepted")
	}
}

func TestMissingFileIsEmpty(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatal(err)
	}
	if h := c.Lookup("x"); h.HostName != "x" || h.User != "" || h.Port != 0 {
		t.Errorf("%+v", h)
	}
	if c, err := Load(""); err != nil || c.Lookup("x").HostName != "x" {
		t.Errorf("no path: %v", err)
	}
}

func TestBadLines(t *testing.T) {
	for _, text := range []string{"Host\n", "User\n", "Match\n", "Host a\n  User \"unterminated\n"} {
		if _, err := Parse(strings.NewReader(text), "config"); err == nil {
			t.Errorf("%q accepted", text)
		}
	}
}

func TestWildcard(t *testing.T) {
	for _, tc := range []struct {
		p, s string
		want bool
	}{
		{"*", "", true}, {"*", "abc", true}, {"a*c", "abc", true}, {"a*c", "ac", true},
		{"a?c", "abc", true}, {"a?c", "ac", false}, {"*.example.com", "x.example.com", true},
		{"*.example.com", "example.com", false}, {"abc", "abcd", false}, {"**b", "ab", true},
	} {
		if got := wildcard(tc.p, tc.s); got != tc.want {
			t.Errorf("wildcard(%q, %q) = %v", tc.p, tc.s, got)
		}
	}
}

func TestNoAgent(t *testing.T) {
	c := parse(t, "Host a\n  IdentitiesOnly yes\nHost b\n  IdentityAgent none\nHost c\n  IdentitiesOnly no\n  IdentityAgent ~/agent.sock\n")
	for alias, want := range map[string]bool{"a": true, "b": true, "c": false, "d": false} {
		if got := c.Lookup(alias).NoAgent; got != want {
			t.Errorf("%s: NoAgent %v", alias, got)
		}
	}
}
