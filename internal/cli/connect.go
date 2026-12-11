package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/config"
	"github.com/lawless0910/LawBridge/internal/sshx"
	"github.com/lawless0910/LawBridge/internal/uplink"
)

// stopWait is how long ending a session waits for the guard's verdict.
const stopWait = uplink.DefaultStopTimeout

// restartModules restart a service when applied, so they need consent
// (spec 8.5): LawBridge never restarts a container runtime on its own.
var restartModules = []string{"docker", "containerd"}

var knownModules = []string{"shell", "apt", "dnf", "yum", "podman", "docker", "containerd"}

// connectFlags are the options of one connect.
type connectFlags struct {
	profiles  []string // nil: from config.yaml and the distro
	apply     []string // nil: shell and the distro's package manager
	noShell   bool
	restartOK bool
	ttl       time.Duration // 0: from config.yaml
	idle      time.Duration
	idleSet   bool
	jump      string
}

func cmdConnect(e *Env, args []string) int {
	fl := e.flags("connect", "<host> [flags]")
	profiles := fl.String("profile", "", "comma-separated allowlist profiles to use besides the defaults\n(default: the defaults, the host's and the distro's, from config.yaml)")
	apply := fl.String("apply", "", "comma-separated guard modules: shell, apt, dnf, yum, podman, docker, containerd\n(default: shell and the server's package manager)")
	noShell := fl.Bool("no-shell", false, "do not set proxy variables for login shells")
	restart := fl.Bool("yes-restart-docker", false, "allow the docker and containerd modules, which restart those services")
	ttl := fl.Duration("ttl", 0, "end the session after this long, 1m to 24h (default from config.yaml: 8h)")
	idle := fl.String("idle", "", "end the session after this long without a proxy request; 0 = never\n(default from config.yaml: 30m)")
	jump := fl.String("jump", "", jumpHelp)
	pos, code, done := parse(fl, args, 1)
	if done {
		return code
	}
	f := connectFlags{noShell: *noShell, restartOK: *restart, ttl: *ttl, jump: *jump}
	if *profiles != "" {
		f.profiles = splitList(*profiles)
	}
	if *apply != "" {
		f.apply = splitList(*apply)
		for _, m := range f.apply {
			if !slices.Contains(knownModules, m) {
				fmt.Fprintf(e.Stderr, "lawbridge: unknown module %q (known: %s)\n", m, strings.Join(knownModules, ", "))
				return ExitUsage
			}
			if slices.Contains(restartModules, m) && !f.restartOK {
				fmt.Fprintf(e.Stderr, "lawbridge: the %s module restarts %s on the server; add --yes-restart-docker if that is fine now\n", m, m)
				return ExitUsage
			}
		}
	}
	if f.ttl != 0 && (f.ttl < time.Minute || f.ttl > 24*time.Hour) {
		fmt.Fprintln(e.Stderr, "lawbridge: --ttl must be between 1m and 24h")
		return ExitUsage
	}
	if *idle != "" {
		d, err := time.ParseDuration(*idle)
		if err != nil || d < 0 {
			fmt.Fprintf(e.Stderr, "lawbridge: bad --idle %q (examples: 30m, 2h, 0)\n", *idle)
			return ExitUsage
		}
		f.idle, f.idleSet = d, true
	}
	return e.connect(pos[0], f)
}

func (e *Env) connect(host string, f connectFlags) int {
	cfg, err := e.loadConfig()
	if err != nil {
		return e.fail("%s: %v", e.Paths.Config, err)
	}
	sink := audit.Discard
	if w, err := audit.Open(e.Paths.Audit, 0, 0); err != nil {
		e.note("lawbridge: warning: no audit log: %v", err)
	} else {
		defer w.Close()
		sink = w
	}

	ctx, release := e.interruptible(context.Background())
	c, t, err := e.open(ctx, host, f.jump)
	if err != nil {
		release()
		return e.fail("%s", describe(err, t))
	}
	defer c.Close()
	sess, domains, err := e.startSession(ctx, c, t, host, cfg, f, sink)
	release()
	if err != nil {
		return e.fail("%s", describe(err, t))
	}
	e.printReady(t, sess, domains, f.apply)

	ctl, err := startControl(e.Paths.Run, t.String(), sess.ID)
	if err != nil {
		e.note("lawbridge: warning: %v; end this session with Ctrl+C", err)
	} else {
		defer ctl.close()
		if e.Started != nil {
			e.Started(&ctl.info)
		}
	}
	var stops chan chan<- string
	if ctl != nil {
		stops = ctl.stops
	}

	var replies []chan<- string
	stopping := false
	for {
		select {
		case <-sess.Done():
			r := sess.Result()
			for _, reply := range replies {
				reply <- "ended " + r.Reason + " " + verdict(r)
			}
			return e.printEnd(t, r, slices.Contains(sess.Ready.Applied, "shell"))
		case reply := <-stops:
			replies = append(replies, reply)
			if !stopping {
				stopping = true
				e.note("Stopping (asked by lawbridge stop)…")
				go sess.Stop()
			}
		case <-e.Interrupt:
			if stopping {
				e.note("Leaving without waiting. The guard puts %s back on its own within about 20 seconds; check with: lawbridge status %s", t.Host, t)
				return ExitError
			}
			stopping = true
			e.note("Stopping: the guard is putting %s back as it was… (Ctrl+C again to leave at once)", t.Host)
			go sess.Stop()
		}
	}
}

// startSession checks the guard and starts the session.
func (e *Env) startSession(ctx context.Context, c *sshx.Client, t sshx.Target, alias string, cfg *config.Config, f connectFlags, sink audit.Sink) (*uplink.Session, []string, error) {
	g, err := uplink.Check(ctx, c)
	if err != nil {
		return nil, nil, err
	}
	if !g.Usable() {
		switch {
		case !g.Present:
			return nil, nil, fmt.Errorf("lawbridge-guard is not installed on %s. Run: lawbridge install %s", t.Host, t)
		case g.Problem != "":
			return nil, nil, fmt.Errorf("the lawbridge-guard on %s cannot be used: %s. Run: lawbridge install %s", t.Host, g.Problem, t)
		}
		return nil, nil, fmt.Errorf("sudo on %s does not let %s run lawbridge-guard. Run: lawbridge install %s", t.Host, t.User, t)
	}
	distro := config.ParseOSRelease(g.OSRelease)

	var profiles []string
	if f.profiles != nil {
		profiles = append(slices.Clone(cfg.Defaults.Profiles), f.profiles...)
		slices.Sort(profiles)
		profiles = slices.Compact(profiles)
	} else {
		// config.yaml's hosts are keyed by the name as typed, or the address.
		key := t.Host
		if _, ok := cfg.Hosts[alias]; ok {
			key = alias
		}
		profiles = cfg.ProfilesFor(key, distro)
	}
	pol, err := cfg.Policy(profiles)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", e.Paths.Config, err)
	}
	domains := cfg.Domains(profiles)
	if len(domains) == 0 && len(cfg.AllowCIDRs) == 0 {
		return nil, nil, fmt.Errorf("no domain is allowed for %s (%s, profiles: %s). Add a profile for it in %s, or pass --profile",
			t.Host, distroName(distro), strings.Join(profiles, ", "), e.Paths.Config)
	}

	apply := f.apply
	if apply == nil {
		apply = distro.Modules()
	}
	if f.noShell {
		apply = slices.DeleteFunc(slices.Clone(apply), func(m string) bool { return m == "shell" })
	}
	o := uplink.Options{
		Host:      t.String(),
		Policy:    pol,
		TTL:       time.Duration(cfg.Defaults.TTL),
		Idle:      time.Duration(cfg.Defaults.Idle),
		Apply:     apply,
		RestartOK: f.restartOK,
		RateLimit: cfg.RateLimit(),
		Audit:     sink,
		OnMessage: func(m uplink.Message) {
			switch {
			case m.Kind == "WARN":
				e.note("[guard] warning: %s: %s", m.Module, m.Text)
			case !strings.HasPrefix(m.Text, "ending: "):
				e.note("[guard] %s", m.Text)
			}
		},
	}
	if f.ttl != 0 {
		o.TTL = f.ttl
	}
	if f.idleSet {
		o.Idle = f.idle
	}
	if e.Adjust != nil {
		e.Adjust(&o)
	}
	e.note("Starting the session (profiles: %s; modules: %s)…", strings.Join(profiles, ", "), strings.Join(apply, ", "))
	sess, err := uplink.Start(ctx, c, o)
	return sess, domains, err
}

// printReady describes the session. Modules that are not on the server are
// left out unless asked for by name (explicit).
func (e *Env) printReady(t sshx.Target, s *uplink.Session, domains, explicit []string) {
	r := s.Ready
	w := e.Stdout
	fmt.Fprintf(w, "Internet is on for %s through this machine until %s (session %s).\n", t, r.Expires.Local().Format("15:04"), s.ID)
	applied := strings.Join(r.Applied, ", ")
	if len(r.Skipped) > 0 {
		var sk []string
		for _, x := range r.Skipped {
			if x.Reason != "not-found" || slices.Contains(explicit, x.Module) {
				sk = append(sk, x.Module+" ("+x.Reason+")")
			}
		}
		if len(sk) > 0 {
			applied += "; skipped: " + strings.Join(sk, ", ")
		}
	}
	fmt.Fprintf(w, "  applied: %s\n", applied)
	fmt.Fprintf(w, "  allowed: %s\n", strings.Join(domains, ", "))
	ends := "at Ctrl+C, lawbridge stop " + t.String() + ", or if this connection drops"
	if idle := s.IdleTimeout(); idle > 0 {
		ends = fmt.Sprintf("after %v without a request, %s", idle, ends)
	}
	fmt.Fprintf(w, "  ends:    %s; the server then goes back to how it was.\n", ends)
	switch {
	case slices.Contains(r.Applied, "apt") && slices.Contains(r.Applied, "shell"):
		fmt.Fprintln(w, "  On the server, sudo apt update works now. Shells already open: . /etc/profile.d/zz-lawbridge.sh (new ones have it).")
	case slices.Contains(r.Applied, "shell"):
		fmt.Fprintln(w, "  On the server, shells already open: . /etc/profile.d/zz-lawbridge.sh (new ones have it).")
	}
}

var endReasons = map[string]string{
	"stop":            "asked",
	"idle":            "no request within the idle time",
	"ttl":             "the session's time is up",
	"auth_abuse":      "something on the server used a wrong proxy token too often",
	"no-heartbeat":    "the guard stopped hearing from this machine",
	"eof":             "the control channel closed",
	"firewall-lost":   "the session's firewall was removed and could not be set up again",
	"guard_exit":      "the guard stopped unexpectedly",
	"connection_lost": "the SSH connection was lost",
}

// verdict is the guard's revert verdict in one word.
func verdict(r uplink.Result) string {
	switch {
	case r.OK():
		return "ok"
	case strings.HasPrefix(r.Reverted, "partial"):
		return "partial"
	}
	return "unconfirmed"
}

// printEnd reports how the session ended. The exit code is 0 only when the
// guard confirmed the server is back to how it was and nothing went wrong.
func (e *Env) printEnd(t sshx.Target, r uplink.Result, shell bool) int {
	why := endReasons[r.Reason]
	if why == "" {
		why = r.Reason
	}
	w := e.Stdout
	code := ExitOK
	switch {
	case r.OK():
		fmt.Fprintf(w, "Internet is off for %s (%s). The server is back to how it was.\n", t, why)
	case strings.HasPrefix(r.Reverted, "partial"):
		fmt.Fprintf(w, "Internet is off for %s (%s), but the guard could not undo everything: %s.\n"+
			"The next session cleans up first; or run: lawbridge sweep %s\n",
			t, why, strings.TrimSpace(strings.TrimPrefix(r.Reverted, "partial")), t)
		code = ExitError
	default:
		fmt.Fprintf(w, "Internet is off for %s (%s). The guard did not confirm the revert; it puts the server back "+
			"on its own within about 20 seconds. Check with: lawbridge status %s\n", t, why, t)
		code = ExitError
	}
	switch r.Reason {
	case "stop", "idle", "ttl":
	default:
		code = ExitError
	}
	if shell {
		fmt.Fprintln(w, "  Shells on the server that loaded the proxy variables: unset http_proxy https_proxy HTTP_PROXY HTTPS_PROXY")
	}
	return code
}

// loadConfig reads config.yaml, writing the defaults there first so the
// person finds a file to edit (like the desktop app).
func (e *Env) loadConfig() (*config.Config, error) {
	if err := os.MkdirAll(e.Paths.Dir, 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Stat(e.Paths.Config); errors.Is(err, fs.ErrNotExist) {
		_ = config.WriteDefault(e.Paths.Config)
	}
	return config.Load(e.Paths.Config)
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}
