package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lawless0910/LawBridge/internal/config"
	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/uplink"
)

// guardTimeout bounds install, uninstall, status and sweep, including
// the time spent typing passwords.
const guardTimeout = 10 * time.Minute

const jumpHelp = "connect through this host, or a comma-separated chain (like ssh -J); none ignores ProxyJump in ~/.ssh/config"

// open resolves a <host> argument and logs in.
func (e *Env) open(ctx context.Context, host, jump string) (*sshx.Client, sshx.Target, error) {
	cfg, err := e.resolve(host, jump)
	if err != nil {
		return nil, sshx.Target{Host: host}, err
	}
	e.note("Connecting to %s…", cfg.Target)
	c, err := sshx.Dial(ctx, cfg)
	return c, cfg.Target, err
}

// guardCommand parses "<host> [--jump host]", logs in and runs f.
func (e *Env) guardCommand(name string, args []string, f func(ctx context.Context, c *sshx.Client, t sshx.Target) int) int {
	fs := e.flags(name, "<host> [--jump host]")
	jump := fs.String("jump", "", jumpHelp)
	pos, code, done := parse(fs, args, 1)
	if done {
		return code
	}
	ctx, release := e.interruptible(context.Background())
	defer release()
	ctx, cancel := context.WithTimeout(ctx, guardTimeout)
	defer cancel()
	c, t, err := e.open(ctx, pos[0], *jump)
	if err != nil {
		return e.fail("%s", describe(err, t))
	}
	defer c.Close()
	return f(ctx, c, t)
}

func cmdInstall(e *Env, args []string) int {
	return e.guardCommand("install", args, func(ctx context.Context, c *sshx.Client, t sshx.Target) int {
		g, err := uplink.Check(ctx, c)
		if err != nil {
			return e.fail("%s", describe(err, t))
		}
		switch {
		case g.Usable():
			fmt.Fprintf(e.Stdout, "lawbridge-guard is already installed on %s for %s, the same version as this LawBridge.\n", t.Host, t.User)
			return ExitOK
		case g.Problem != "":
			e.note("The lawbridge-guard on %s cannot be used (%s); installing this version over it.", t.Host, g.Problem)
		case g.Present:
			e.note("lawbridge-guard is on %s but %s may not run it yet; adding %s to its sudoers rule.", t.Host, t.User, t.User)
		}
		e.note("Installing lawbridge-guard on %s (sudo asks for the password of %s once, if it needs one)…", t.Host, t.User)
		if err := uplink.Install(ctx, c, t.User, e.con.sudoPassword(ctx, t)); err != nil {
			return e.fail("install failed: %s", describe(err, t))
		}
		if g, err = uplink.Check(ctx, c); err != nil {
			return e.fail("%s", describe(err, t))
		}
		if !g.Usable() {
			if g.Problem != "" {
				return e.fail("the guard is still not usable after installing: %s", g.Problem)
			}
			return e.fail("sudo still does not let %s run lawbridge-guard after installing", t.User)
		}
		fmt.Fprintf(e.Stdout, "Installed on %s: /usr/local/sbin/lawbridge-guard, /etc/sudoers.d/lawbridge "+
			"(lets %s run only the guard's start, status and sweep without a password) and lawbridge-sweep.service "+
			"(cleans up at boot).\nNext: lawbridge connect %s\n", t.Host, t.User, t)
		return ExitOK
	})
}

func cmdUninstall(e *Env, args []string) int {
	return e.guardCommand("uninstall", args, func(ctx context.Context, c *sshx.Client, t sshx.Target) int {
		e.note("Removing lawbridge-guard from %s (sudo may ask for the password of %s)…", t.Host, t.User)
		if err := uplink.Uninstall(ctx, c, e.con.sudoPassword(ctx, t)); err != nil {
			return e.fail("uninstall failed: %s", describe(err, t))
		}
		fmt.Fprintf(e.Stdout, "Removed lawbridge-guard, its sudoers rule and lawbridge-sweep.service from %s, "+
			"after undoing anything a session had left.\n", t.Host)
		return ExitOK
	})
}

func cmdStatus(e *Env, args []string) int {
	return e.guardCommand("status", args, func(ctx context.Context, c *sshx.Client, t sshx.Target) int {
		g, err := uplink.Check(ctx, c)
		if err != nil {
			return e.fail("%s", describe(err, t))
		}
		w := e.Stdout
		fmt.Fprintf(w, "server:    %s (%s)\n", t, distroName(config.ParseOSRelease(g.OSRelease)))
		switch {
		case !g.Present:
			fmt.Fprintf(w, "guard:     not installed (lawbridge install %s)\n", t)
			return ExitOK
		case g.Problem != "":
			fmt.Fprintf(w, "guard:     installed but not usable: %s (lawbridge install %s puts this version back)\n", g.Problem, t)
		case !g.Allowed:
			fmt.Fprintf(w, "guard:     installed, but sudo does not let %s run it (lawbridge install %s)\n", t.User, t)
		default:
			fmt.Fprintln(w, "guard:     installed, the same version as this LawBridge")
		}
		st, err := uplink.GuardStatus(ctx, c)
		if errors.Is(err, uplink.ErrNotInstalled) {
			return ExitOK // reported above
		}
		if err != nil {
			return e.fail("%s", describe(err, t))
		}
		session := "none"
		if st.Session != "" {
			session = st.Session
		}
		fmt.Fprintf(w, "session:   %s\n", session)
		switch {
		case len(st.Leftovers) > 0:
			fmt.Fprintf(w, "leftovers: %s (lawbridge sweep %s removes them)\n", strings.Join(st.Leftovers, "; "), t)
		case st.Clean:
			fmt.Fprintln(w, "leftovers: none")
		}
		return ExitOK
	})
}

func cmdSweep(e *Env, args []string) int {
	return e.guardCommand("sweep", args, func(ctx context.Context, c *sshx.Client, t sshx.Target) int {
		if err := uplink.Sweep(ctx, c); err != nil {
			var ge *uplink.GuardError
			if errors.As(err, &ge) && ge.Code == "busy" {
				return e.fail("a session is running on %s (%s); sweep waits until it ends", t.Host, ge.Text)
			}
			return e.fail("%s", describe(err, t))
		}
		fmt.Fprintf(e.Stdout, "Swept %s: nothing of earlier sessions is left.\n", t.Host)
		return ExitOK
	})
}

func distroName(d config.Distro) string {
	if d.ID == "" {
		return "unknown OS"
	}
	if d.Version == "" {
		return d.ID
	}
	return d.ID + " " + d.Version
}
