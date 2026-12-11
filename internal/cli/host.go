package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/lawless0910/LawBridge/internal/sshconfig"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

// resolve turns a <host> argument (user@host[:port], or an alias in
// ~/.ssh/config) into a connection config. jump, when set, replaces the
// config's ProxyJump: a comma-separated list of hosts, or "none".
func (e *Env) resolve(arg, jump string) (sshx.Config, error) {
	sc, err := sshconfig.Load(e.Paths.SSHConfig)
	if err != nil {
		return sshx.Config{}, err
	}
	if e.LocalUser != "" {
		sc.LocalUser = e.LocalUser
	}
	cfg, h, err := e.hostConfig(sc, arg)
	if err != nil {
		return sshx.Config{}, err
	}
	hops := h.ProxyJump
	if jump != "" {
		hops = nil
		if !strings.EqualFold(jump, "none") {
			for _, j := range strings.Split(jump, ",") {
				if j = strings.TrimSpace(j); j != "" {
					hops = append(hops, j)
				}
			}
		}
	}
	// ProxyJump a,b: a first, then b through a, then the server through b.
	// A jump host's own ProxyJump is not followed.
	var prev *sshx.Config
	for _, hop := range hops {
		jc, _, err := e.hostConfig(sc, hop)
		if err != nil {
			return sshx.Config{}, fmt.Errorf("jump host %s: %w", hop, err)
		}
		jc.Jump = prev
		prev = &jc
	}
	cfg.Jump = prev
	return cfg, nil
}

// hostConfig applies ~/.ssh/config to one host as typed.
func (e *Env) hostConfig(sc *sshconfig.Config, arg string) (sshx.Config, sshconfig.Host, error) {
	t, err := sshx.ParseTarget(arg)
	if err != nil {
		return sshx.Config{}, sshconfig.Host{}, err
	}
	h := sc.Lookup(t.Host)
	if len(h.Unsupported) > 0 {
		return sshx.Config{}, h, fmt.Errorf("%s sets %s for %s, which LawBridge does not support (use ProxyJump or --jump)",
			e.Paths.SSHConfig, strings.Join(h.Unsupported, ", "), t.Host)
	}
	target := sshx.Target{User: t.User, Host: h.HostName, Port: t.Port}
	if target.User == "" {
		target.User = h.User
	}
	if target.User == "" {
		target.User = sc.LocalUser
	}
	if !explicitPort(arg) && h.Port != 0 {
		target.Port = h.Port
	}
	if err := target.Validate(); err != nil {
		return sshx.Config{}, h, err
	}
	auth := sshx.AuthOptions{UseAgent: e.UseAgent && !h.NoAgent, AllowPassword: true}
	// Like ssh: IdentityFile lines replace the default keys, and files
	// that do not exist are skipped.
	if len(h.IdentityFiles) == 0 {
		auth.DefaultKeyDir = e.Paths.KeyDir
	}
	for _, f := range sc.IdentityFiles(h, target.User, target.Port) {
		if _, err := os.Stat(f); err == nil {
			auth.KeyFiles = append(auth.KeyFiles, f)
		}
	}
	return sshx.Config{
		Target:        target,
		Auth:          auth,
		HostKeys:      sshx.NewHostKeys(e.Paths.KnownHosts, e.Paths.UserKnownHosts),
		Prompter:      prompter{e.con},
		ClientVersion: e.ClientVersion,
	}, h, nil
}

// explicitPort reports whether a host argument names its port.
func explicitPort(arg string) bool {
	if i := strings.LastIndex(arg, "@"); i >= 0 {
		arg = arg[i+1:]
	}
	if strings.HasPrefix(arg, "[") {
		return strings.Contains(arg, "]:")
	}
	return strings.Count(arg, ":") == 1
}
