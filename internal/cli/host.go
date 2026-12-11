package cli

import (
	"github.com/lawless0910/LawBridge/internal/sshconfig"
	"github.com/lawless0910/LawBridge/internal/sshhost"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

// resolve turns a <host> argument (user@host[:port], or an alias in
// ~/.ssh/config) into a connection config. jump, when set, replaces the
// config's ProxyJump: a comma-separated list of hosts, or "none".
func (e *Env) resolve(arg, jump string) (sshx.Config, error) {
	user := e.LocalUser
	if user == "" {
		user = sshconfig.CurrentUser()
	}
	r := sshhost.Resolver{ConfigPath: e.Paths.SSHConfig, DefaultUser: user, KeyDir: e.Paths.KeyDir, UseAgent: e.UseAgent}
	cfg, err := r.Resolve(arg, jump)
	if err != nil {
		return sshx.Config{}, err
	}
	hostKeys := sshx.NewHostKeys(e.Paths.KnownHosts, e.Paths.UserKnownHosts)
	sshhost.Each(&cfg, func(c *sshx.Config) {
		c.HostKeys = hostKeys
		c.Prompter = prompter{e.con}
		c.ClientVersion = e.ClientVersion
	})
	return cfg, nil
}
