package firewall

import (
	"regexp"
	"strconv"
	"strings"
)

// ufw: the rules come from "ufw show added", which lists them as the
// commands that made them, active or not, once per rule (not once per
// IP version). Deleting one is "ufw delete" with the same words.

var ufwVersionRE = regexp.MustCompile(`(\d+)\.(\d+)`)

// parseUFWState reads whether ufw is active.
func (s *State) parseUFWState(sec map[string][]string) bool {
	if m := ufwVersionRE.FindStringSubmatch(first(sec["ufwversion"])); m != nil {
		s.ufwVersion[0], _ = strconv.Atoi(m[1])
		s.ufwVersion[1], _ = strconv.Atoi(m[2])
	}
	return strings.HasPrefix(first(sec["ufwstatus"]), "Status: active")
}

// ufwApps are application profiles whose ports are well known.
var ufwApps = map[string][2]string{
	"openssh": {"tcp", "22"}, "ssh": {"tcp", "22"},
	"nginx full": {"tcp", "80,443"}, "nginx http": {"tcp", "80"}, "nginx https": {"tcp", "443"},
	"apache full": {"tcp", "80,443"}, "apache": {"tcp", "80"}, "apache secure": {"tcp", "443"},
	"www": {"tcp", "80"}, "www full": {"tcp", "80,443"}, "www secure": {"tcp", "443"},
}

func (s *State) parseUFW(sec map[string][]string) {
	s.Enabled = strings.HasPrefix(first(sec["ufwstatus"]), "Status: active")
	s.Policy = ActDeny
	for _, l := range sec["ufwstatus"] {
		if v, ok := strings.CutPrefix(l, "Default: "); ok {
			in, _, _ := strings.Cut(v, " (incoming)")
			s.Policy = ufwPolicy(strings.TrimSpace(in))
		}
	}
	if !s.Enabled {
		if v := first(sec["ufwdefault"]); v != "" {
			_, p, _ := strings.Cut(v, "=")
			s.Policy = ufwPolicy(strings.ToLower(strings.Trim(p, `" `)))
		}
	}
	for _, l := range sec["ufwadded"] {
		l = strings.TrimSpace(l)
		args, ok := strings.CutPrefix(l, "ufw ")
		if !ok {
			continue
		}
		s.ufwAdded = append(s.ufwAdded, args)
		r := parseUFWRule(args)
		r.Text = l
		if ufwSafe(args) {
			r.ID = "ufw|" + args
		}
		s.Rules = append(s.Rules, r)
	}
	if !s.Enabled {
		s.Notes = append(s.Notes, "ufw đang tắt: các quy tắc bên dưới chưa có hiệu lực.")
	}
}

func ufwPolicy(p string) string {
	switch strings.ToLower(p) {
	case "allow", "accept":
		return ActAllow
	case "reject":
		return ActReject
	}
	return ActDeny
}

// ufwSafeRE is what a rule's words may hold to be passed back to "ufw
// delete" as they are.
var ufwSafeRE = regexp.MustCompile(`^[A-Za-z0-9 ./:,_'\-]+$`)

func ufwSafe(args string) bool {
	return ufwSafeRE.MatchString(args) && len(args) < 300 && strings.Count(args, "'")%2 == 0
}

// ufwWords splits ufw's words, keeping 'quoted words' together.
func ufwWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, had := false, false
	for _, r := range s {
		switch {
		case r == '\'':
			in = !in
			had = true
		case r == ' ' && !in:
			if cur.Len() > 0 || had {
				out = append(out, cur.String())
			}
			cur.Reset()
			had = false
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 || had {
		out = append(out, cur.String())
	}
	return out
}

// parseUFWRule reads one rule's words, as "ufw show added" gives them.
func parseUFWRule(args string) Rule {
	w := ufwWords(args)
	r := Rule{Dir: "in", Action: ActOther}
	i := 0
	next := func() string {
		if i < len(w) {
			i++
			return w[i-1]
		}
		return ""
	}
	if i < len(w) && w[i] == "route" {
		r.Dir = "fwd"
		i++
	}
	switch a := next(); a {
	case "allow":
		r.Action = ActAllow
	case "deny":
		r.Action = ActDeny
	case "reject":
		r.Action = ActReject
	case "limit":
		r.Action = ActLimit
	}
	for i < len(w) {
		switch t := next(); t {
		case "in":
			r.Dir = "in"
		case "out":
			r.Dir = "out"
		case "on":
			r.Iface = next()
		case "log", "log-all":
		case "proto":
			r.Proto = next()
		case "from":
			if v := next(); v != "any" {
				r.Source = v
			}
			if i < len(w) && w[i] == "port" {
				i++
				next() // a source port: shown in the text
			}
		case "to":
			next() // the destination address: shown in the text
			if i < len(w) && w[i] == "port" {
				i++
				r.Ports = next()
			}
			if i < len(w) && w[i] == "app" {
				i++
				r.Service = next()
			}
		case "app":
			r.Service = next()
		case "comment":
			r.Comment = next()
		default:
			// "22/tcp", "8000:8100/udp", "80,443/tcp", "22" or an app.
			port, proto, _ := strings.Cut(t, "/")
			if ufwPortRE.MatchString(port) {
				r.Ports = port
				if proto != "" {
					r.Proto = proto
				}
			} else if t != "" {
				r.Service = t
			}
		}
	}
	if r.Service != "" {
		if app, ok := ufwApps[strings.ToLower(r.Service)]; ok && r.Ports == "" {
			r.Proto, r.Ports = app[0], app[1]
		}
	}
	r.Ports = strings.ReplaceAll(r.Ports, ":", "-")
	if strings.Contains(r.Source, ":") {
		r.Family = "ipv6"
	} else if r.Source != "" {
		r.Family = "ipv4"
	}
	return r
}

var ufwPortRE = regexp.MustCompile(`^\d+([:,]\d+)*$`)
