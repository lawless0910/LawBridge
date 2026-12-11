// Package sshhost turns a host as the person typed it (user@host[:port], or
// an alias from ~/.ssh/config) into connection configs, the way ssh does:
// HostName, User, Port, IdentityFile, IdentitiesOnly / IdentityAgent and
// ProxyJump from the config, with what was typed winning. The desktop app
// and the CLI both use it.
package sshhost

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/lawless0910/LawBridge/internal/sshconfig"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

// Resolver holds what resolution needs besides the host.
type Resolver struct {
	// ConfigPath is the OpenSSH client config (~/.ssh/config); a missing
	// file means no config.
	ConfigPath string
	// DefaultUser is used when neither the host nor the config names a
	// user; "" makes that an error (ErrNoUser).
	DefaultUser string
	// KeyDir holds the default keys (id_ed25519, ...), tried when the
	// config names no IdentityFile.
	KeyDir string
	// UseAgent tries ssh-agent, unless the config turns it off.
	UseAgent bool
}

// ErrNoUser means no user was typed and the config names none.
var ErrNoUser = errors.New("no user: type user@host, or set User in ~/.ssh/config")

// Resolve returns the config for host, with its jump hosts in Jump. jump,
// when set, replaces the config's ProxyJump: a comma-separated list of
// hosts, or "none". Only Target, Auth and Jump are filled in; the caller
// adds host keys, prompter and the rest to every config of the chain
// (see Each).
func (r Resolver) Resolve(host, jump string) (sshx.Config, error) {
	sc, err := sshconfig.Load(r.ConfigPath)
	if err != nil {
		return sshx.Config{}, err
	}
	cfg, h, err := r.one(sc, host)
	if err != nil {
		return sshx.Config{}, err
	}
	hops := h.ProxyJump
	if jump = strings.TrimSpace(jump); jump != "" {
		hops = nil
		if !strings.EqualFold(jump, "none") {
			for _, j := range strings.Split(jump, ",") {
				if j = strings.TrimSpace(j); j != "" {
					hops = append(hops, j)
				}
			}
		}
	}
	// ProxyJump a,b: a first, then b through a, then the host through b.
	// A jump host's own ProxyJump is not followed.
	var prev *sshx.Config
	for _, hop := range hops {
		jc, _, err := r.one(sc, hop)
		if err != nil {
			return sshx.Config{}, fmt.Errorf("jump host %s: %w", hop, err)
		}
		jc.Jump = prev
		prev = &jc
	}
	cfg.Jump = prev
	return cfg, nil
}

// one applies the config to a single host as typed.
func (r Resolver) one(sc *sshconfig.Config, arg string) (sshx.Config, sshconfig.Host, error) {
	t, err := sshx.ParseTarget(arg)
	if err != nil {
		return sshx.Config{}, sshconfig.Host{}, err
	}
	if r.DefaultUser != "" {
		sc.LocalUser = r.DefaultUser
	}
	h := sc.Lookup(t.Host)
	if len(h.Unsupported) > 0 {
		return sshx.Config{}, h, fmt.Errorf("%s sets %s for %s, which LawBridge does not support (use ProxyJump)",
			r.ConfigPath, strings.Join(h.Unsupported, ", "), t.Host)
	}
	target := sshx.Target{User: t.User, Host: h.HostName, Port: t.Port}
	if target.User == "" {
		target.User = h.User
	}
	if target.User == "" {
		if r.DefaultUser == "" {
			return sshx.Config{}, h, ErrNoUser
		}
		target.User = r.DefaultUser
	}
	if !ExplicitPort(arg) && h.Port != 0 {
		target.Port = h.Port
	}
	if err := target.Validate(); err != nil {
		return sshx.Config{}, h, err
	}
	auth := sshx.AuthOptions{UseAgent: r.UseAgent && !h.NoAgent, AllowPassword: true}
	// Like ssh: IdentityFile lines replace the default keys, and files
	// that do not exist are skipped.
	if len(h.IdentityFiles) == 0 {
		auth.DefaultKeyDir = r.KeyDir
	}
	for _, f := range sc.IdentityFiles(h, target.User, target.Port) {
		if _, err := os.Stat(f); err == nil {
			auth.KeyFiles = append(auth.KeyFiles, f)
		}
	}
	return sshx.Config{Target: target, Auth: auth}, h, nil
}

// Each calls f for cfg and every jump host config behind it.
func Each(cfg *sshx.Config, f func(*sshx.Config)) {
	for c := cfg; c != nil; c = c.Jump {
		f(c)
	}
}

// ExplicitPort reports whether a host as typed names its port.
func ExplicitPort(arg string) bool {
	if i := strings.LastIndex(arg, "@"); i >= 0 {
		arg = arg[i+1:]
	}
	if strings.HasPrefix(arg, "[") {
		return strings.Contains(arg, "]:")
	}
	return strings.Count(arg, ":") == 1
}

// ValidJump checks a jump host list as typed (comma-separated hosts, or
// none), without looking anything up.
func ValidJump(jump string) error {
	jump = strings.TrimSpace(jump)
	if jump == "" || strings.EqualFold(jump, "none") {
		return nil
	}
	for _, j := range strings.Split(jump, ",") {
		if _, err := sshx.ParseTarget(strings.TrimSpace(j)); err != nil {
			return fmt.Errorf("jump host %q: %v", strings.TrimSpace(j), err)
		}
	}
	return nil
}
