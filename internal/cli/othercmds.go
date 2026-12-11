package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
)

func cmdStop(e *Env, args []string) int {
	fl := e.flags("stop", "<host>")
	pos, code, done := parse(fl, args, 1)
	if done {
		return code
	}
	cfg, err := e.resolve(pos[0], "none")
	if err != nil {
		return e.fail("%v", err)
	}
	host := cfg.Target.String()
	info, err := readControl(runFile(e.Paths.Run, host))
	if errors.Is(err, fs.ErrNotExist) {
		msg := "no lawbridge connect to " + host + " is running"
		if running := e.running(); len(running) > 0 {
			msg += " (running: " + strings.Join(running, ", ") + ")"
		}
		return e.fail("%s", msg)
	}
	if err != nil {
		return e.fail("%v", err)
	}
	e.note("Stopping the session to %s (pid %d); the guard is putting the server back…", host, info.PID)
	reply, err := info.send("stop", stopWait+15*time.Second)
	if err != nil {
		if _, perr := info.send("ping", 2*time.Second); perr != nil {
			os.Remove(info.path) // that connect is gone
			return e.fail("no lawbridge connect to %s is running (it ended without cleaning up)", host)
		}
		return e.fail("the connect to %s did not answer: %v", host, err)
	}
	// "ended <reason> <ok|partial|unconfirmed>"
	f := strings.Fields(reply)
	switch {
	case len(f) == 3 && f[2] == "ok":
		fmt.Fprintf(e.Stdout, "Stopped. %s is back to how it was.\n", host)
		return ExitOK
	case len(f) == 3 && f[2] == "partial":
		fmt.Fprintf(e.Stdout, "Stopped, but the guard could not undo everything on %s; run: lawbridge sweep %s\n", host, host)
	case len(f) == 3:
		fmt.Fprintf(e.Stdout, "Stopped; the guard did not confirm the revert (it reverts on its own). Check with: lawbridge status %s\n", host)
	default:
		fmt.Fprintf(e.Stdout, "The session to %s had already ended.\n", host)
		return ExitOK
	}
	return ExitError
}

// running lists the hosts of running connects, from their run files.
func (e *Env) running() []string {
	files, _ := filepath.Glob(filepath.Join(e.Paths.Run, "*.json"))
	var out []string
	for _, f := range files {
		if i, err := readControl(f); err == nil {
			out = append(out, i.Host)
		}
	}
	slices.Sort(out)
	return out
}

func cmdLog(e *Env, args []string) int {
	fl := e.flags("log", "[--host h] [--since 1h] [--json]")
	host := fl.String("host", "", "only events of this server (part of user@host[:port] is enough)")
	since := fl.String("since", "", "only events newer than this: a duration (1h, 30m) or a date (2026-12-11 or 2026-12-11T15:04)")
	raw := fl.Bool("json", false, "print the JSON lines as they are in the file")
	if _, code, done := parse(fl, args, 0); done {
		return code
	}
	var from time.Time
	if *since != "" {
		t, err := parseSince(*since, e.Now())
		if err != nil {
			fmt.Fprintf(e.Stderr, "lawbridge: bad --since %q (examples: 1h, 30m, 2026-12-11)\n", *since)
			return ExitUsage
		}
		from = t
	}
	// Oldest first: audit.jsonl.N … audit.jsonl.1, then audit.jsonl.
	files, _ := filepath.Glob(e.Paths.Audit + ".*")
	slices.SortFunc(files, func(a, b string) int { return rotation(b) - rotation(a) })
	files = append(files, e.Paths.Audit)
	n := 0
	for _, path := range files {
		f, err := os.Open(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return e.fail("%v", err)
		}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			var ev audit.Event
			if json.Unmarshal(sc.Bytes(), &ev) != nil {
				continue
			}
			if !from.IsZero() && ev.TS.Before(from) {
				continue
			}
			if *host != "" && !strings.Contains(strings.ToLower(ev.Host), strings.ToLower(*host)) {
				continue
			}
			n++
			if *raw {
				fmt.Fprintln(e.Stdout, sc.Text())
			} else {
				fmt.Fprintln(e.Stdout, formatEvent(ev))
			}
		}
		f.Close()
	}
	if n == 0 && !*raw {
		e.note("No events in %s matching that.", e.Paths.Audit)
	}
	return ExitOK
}

// rotation is N of audit.jsonl.N (0 when it has none).
func rotation(path string) int {
	i := strings.LastIndexByte(path, '.')
	n := 0
	for _, r := range path[i+1:] {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func parseSince(s string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(s); err == nil && d >= 0 {
		return now.Add(-d), nil
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Parse(time.RFC3339, s)
}

// formatEvent prints one audit event on one line.
func formatEvent(ev audit.Event) string {
	parts := []string{ev.TS.Local().Format("2006-01-02 15:04:05"), ev.Host, ev.Event}
	if ev.Method != "" || ev.Target != "" {
		parts = append(parts, strings.TrimSpace(ev.Method+" "+ev.Target))
	}
	if ev.ResolvedIP != "" {
		parts = append(parts, "→ "+ev.ResolvedIP)
	}
	if ev.BytesUp != 0 || ev.BytesDown != 0 {
		parts = append(parts, fmt.Sprintf("↑%s ↓%s", size(ev.BytesUp), size(ev.BytesDown)))
	}
	if ev.DurationMS != 0 {
		parts = append(parts, (time.Duration(ev.DurationMS) * time.Millisecond).Round(time.Millisecond).String())
	}
	if ev.Reason != "" {
		parts = append(parts, "("+ev.Reason+")")
	}
	if ev.SessionID != "" {
		parts = append(parts, "session "+ev.SessionID)
	}
	return strings.Join(parts, "  ")
}

func size(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fMB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fKB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%dB", n)
}

func cmdProfiles(e *Env, args []string) int {
	fl := e.flags("profiles", "")
	if _, code, done := parse(fl, args, 0); done {
		return code
	}
	cfg, err := e.loadConfig()
	if err != nil {
		return e.fail("%s: %v", e.Paths.Config, err)
	}
	w := e.Stdout
	fmt.Fprintf(w, "Profiles in %s:\n", e.Paths.Config)
	names := make([]string, 0, len(cfg.Profiles))
	for name := range cfg.Profiles {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		p := cfg.Profiles[name]
		ports := "443"
		if p.HTTP {
			ports = "80,443"
		}
		domains := strings.Join(p.Domains, ", ")
		if domains == "" {
			domains = "-"
		}
		mark := ""
		if slices.Contains(cfg.Defaults.Profiles, name) {
			mark = " (default)"
		}
		fmt.Fprintf(w, "  %-12s ports %-7s %s%s\n", name, ports, domains, mark)
	}
	auto := "no"
	if cfg.Defaults.AutoDistroProfile {
		auto = "yes (the profile named like the server's distro, e.g. ubuntu)"
	}
	fmt.Fprintf(w, "Every session gets the default profiles; distro profile added: %s.\n", auto)
	if len(cfg.Hosts) > 0 {
		hosts := make([]string, 0, len(cfg.Hosts))
		for h := range cfg.Hosts {
			hosts = append(hosts, h)
		}
		slices.Sort(hosts)
		for _, h := range hosts {
			fmt.Fprintf(w, "  host %s also gets: %s\n", h, strings.Join(cfg.Hosts[h].Profiles, ", "))
		}
	}
	if len(cfg.AllowCIDRs) > 0 {
		fmt.Fprintf(w, "Allowed addresses (allow_cidrs): %s\n", strings.Join(cfg.AllowCIDRs, ", "))
	}
	limit := "none"
	if cfg.Defaults.RateLimitMbps > 0 {
		limit = strconv.FormatFloat(cfg.Defaults.RateLimitMbps, 'f', -1, 64) + " Mbps"
	}
	fmt.Fprintf(w, "Session defaults: ttl %v, idle %v, rate limit %s.\n", time.Duration(cfg.Defaults.TTL), time.Duration(cfg.Defaults.Idle), limit)
	return ExitOK
}
