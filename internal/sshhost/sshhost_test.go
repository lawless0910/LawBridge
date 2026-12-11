package sshhost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lawless0910/LawBridge/internal/sshx"
)

func TestResolve(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "node_key")
	if err := os.WriteFile(key, []byte("not read here"), 0o600); err != nil {
		t.Fatal(err)
	}
	conf := `Host node1
  HostName 10.0.0.5
  User admin
  Port 2222
  IdentityFile ` + filepath.ToSlash(key) + `
  IdentityFile ~/missing_key
  IdentitiesOnly yes
  ProxyJump bastion,inner
Host bastion
  HostName bastion.example
  User jumper
Host old
  ProxyCommand nc %h %p
`
	path := filepath.Join(dir, "config")
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	r := Resolver{ConfigPath: path, DefaultUser: "me", KeyDir: dir, UseAgent: true}

	cfg, err := r.Resolve("node1", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Target.String(); got != "admin@10.0.0.5:2222" {
		t.Errorf("target %s", got)
	}
	if len(cfg.Auth.KeyFiles) != 1 || filepath.FromSlash(cfg.Auth.KeyFiles[0]) != key || cfg.Auth.DefaultKeyDir != "" || cfg.Auth.UseAgent {
		t.Errorf("auth %+v (want only the key that exists: no default keys, no agent)", cfg.Auth)
	}
	// ProxyJump bastion,inner: inner is reached through bastion.
	if cfg.Jump == nil || cfg.Jump.Target.String() != "me@inner" ||
		cfg.Jump.Jump == nil || cfg.Jump.Jump.Target.String() != "jumper@bastion.example" || cfg.Jump.Jump.Jump != nil {
		t.Errorf("jump chain wrong: %+v", cfg.Jump)
	}
	if cfg.Jump.Auth.DefaultKeyDir != dir || !cfg.Jump.Auth.UseAgent {
		t.Errorf("a host without IdentityFile uses the default keys: %+v", cfg.Jump.Auth)
	}
	n := 0
	Each(&cfg, func(*sshx.Config) { n++ })
	if n != 3 {
		t.Errorf("Each visited %d configs, want 3", n)
	}

	// The user and port typed win over the config; jump replaces ProxyJump.
	cfg, err = r.Resolve("root@node1:22", "none")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Target.String() != "root@10.0.0.5" || cfg.Jump != nil {
		t.Errorf("target %s jump %v", cfg.Target, cfg.Jump)
	}
	cfg, err = r.Resolve("plain.example", " bastion ")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Target.String() != "me@plain.example" || cfg.Jump == nil || cfg.Jump.Target.String() != "jumper@bastion.example" {
		t.Errorf("target %s jump %+v", cfg.Target, cfg.Jump)
	}

	if _, err := r.Resolve("old", ""); err == nil || !strings.Contains(err.Error(), "ProxyCommand") {
		t.Errorf("ProxyCommand: %v", err)
	}
	if _, err := r.Resolve("bad host", ""); err == nil {
		t.Error("a host with a space was accepted")
	}
	if _, err := r.Resolve("node1", "bad host"); err == nil || !strings.Contains(err.Error(), "jump host bad host") {
		t.Errorf("bad jump: %v", err)
	}

	// Without a default user, one must come from what was typed or the config.
	r.DefaultUser = ""
	if _, err := r.Resolve("plain.example", ""); !errors.Is(err, ErrNoUser) {
		t.Errorf("no user: %v", err)
	}
	if cfg, err := r.Resolve("bastion", ""); err != nil || cfg.Target.User != "jumper" {
		t.Errorf("user from the config: %+v %v", cfg.Target, err)
	}
	// No config file at all.
	r.ConfigPath = filepath.Join(dir, "missing")
	if cfg, err := r.Resolve("u@h", ""); err != nil || cfg.Target.String() != "u@h" {
		t.Errorf("without a config: %+v %v", cfg.Target, err)
	}
}

func TestExplicitPort(t *testing.T) {
	for in, want := range map[string]bool{
		"h": false, "u@h": false, "h:22": true, "u@h:2222": true,
		"::1": false, "[::1]": false, "[::1]:22": true, "u@[fe80::1]:2": true,
	} {
		if got := ExplicitPort(in); got != want {
			t.Errorf("ExplicitPort(%q) = %v", in, got)
		}
	}
}

func TestValidJump(t *testing.T) {
	for _, ok := range []string{"", " ", "none", "NONE", "a", "u@a:2222", "a, b@c"} {
		if err := ValidJump(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"a b", "u@", "a,:x"} {
		if err := ValidJump(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
