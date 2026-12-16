package firewall

import (
	"regexp"
	"slices"
	"strings"
)

// iptables rules, read from iptables-save and ip6tables-save: the filter
// table's built-in chains. Rules are deleted by repeating them to
// "iptables -D".

type iptRule struct {
	Chain string
	Args  []string // after "-A CHAIN"
	Line  string
}

var iptCounterRE = regexp.MustCompile(`\[\d+:\d+\]`)

// iptWords splits an iptables-save line, keeping "quoted words" together.
func iptWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, had, esc := false, false, false
	for _, r := range s {
		switch {
		case esc:
			cur.WriteRune(r)
			esc = false
		case r == '\\' && in:
			esc = true
		case r == '"':
			in = !in
			had = true
		case (r == ' ' || r == '\t') && !in:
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

// parseSave reads the filter table of an iptables-save dump: the chains'
// policies and their rules.
func parseSave(lines []string) (map[string]string, []iptRule) {
	pol := map[string]string{}
	var rules []iptRule
	table := ""
	for _, l := range lines {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "*"):
			table = l[1:]
		case table != "filter":
		case strings.HasPrefix(l, ":"):
			f := strings.Fields(l[1:])
			if len(f) >= 2 {
				pol[f[0]] = f[1]
			}
		case strings.HasPrefix(l, "-A "):
			w := iptWords(l)
			if len(w) >= 2 {
				rules = append(rules, iptRule{Chain: w[1], Args: w[2:], Line: l})
			}
		}
	}
	return pol, rules
}

func (s *State) parseIptables(sec map[string][]string) view {
	s.iptNft = strings.Contains(first(sec["iptversion"]), "nf_tables")
	pol, rules := parseSave(sec["ipt"])
	pol6, rules6 := parseSave(sec["ip6t"])
	s.ipt6 = s.HasTool("ip6tables") && (len(pol6) > 0 || slices.Contains(sec["ip6t"], "# ip6tables works"))
	var v view
	for _, p := range []map[string]string{pol, pol6} {
		for chain := range p {
			if by := managedBy(chain); by != "" {
				s.addManaged(by, "iptables "+chain)
			}
		}
	}
	read := func(rs []iptRule, fam, tag string, p map[string]string) {
		for _, r := range rs {
			dir := map[string]string{"INPUT": "in", "OUTPUT": "out", "FORWARD": "fwd"}[r.Chain]
			if dir == "" {
				continue
			}
			x := iptReadRule(r.Args)
			x.Dir, x.Family, x.Where, x.Text = dir, fam, r.Chain, r.Line
			x.ID = "ipt|" + tag + "|" + r.Line
			if managedBy(x.Service) != "" {
				x.ID = "" // a jump into another program's chain
			}
			if r.Chain == "INPUT" {
				if x.Action == ActDeny || x.Action == ActReject {
					v.on = true
				}
				if tag == "4" {
					s.iptInput = append(s.iptInput, r)
				} else {
					s.ipt6Input = append(s.ipt6Input, r)
				}
			}
			v.rules = append(v.rules, x)
		}
		if p["INPUT"] == "DROP" {
			v.on = true
		}
	}
	read(rules, "ipv4", "4", pol)
	read(rules6, "ipv6", "6", pol6)
	v.policy = ActAllow
	if pol["INPUT"] == "DROP" {
		v.policy = ActDeny
	} else if n := len(s.iptInput); n > 0 {
		// A catch-all REJECT at the end, as RHEL 7's default has.
		x := iptReadRule(s.iptInput[n-1].Args)
		if x.Action == ActReject && x.Source == "" && x.Ports == "" && x.Proto == "" && x.Iface == "" {
			v.policy = ActReject
		}
	}
	return v
}

// iptReadRule reads a rule's words for people.
func iptReadRule(a []string) Rule {
	r := Rule{Action: ActOther}
	for i := 0; i < len(a); i++ {
		next := func() string {
			if i+1 < len(a) {
				i++
				return a[i]
			}
			return ""
		}
		neg := false
		if a[i] == "!" {
			neg = true
			i++
			if i >= len(a) {
				break
			}
		}
		switch a[i] {
		case "-p", "--protocol":
			r.Proto = next()
		case "--dport", "--dports", "--destination-port", "--destination-ports":
			r.Ports = strings.ReplaceAll(next(), ":", "-")
		case "-s", "--source":
			r.Source = shortHost(next())
			if neg {
				r.Source = "!" + r.Source
			}
		case "-i", "--in-interface":
			r.Iface = next()
		case "--comment":
			r.Comment = next()
		case "--state", "--ctstate":
			v := next()
			if strings.Contains(v, "ESTABLISHED") || strings.Contains(v, "RELATED") {
				r.State = true
			}
		case "-j", "--jump", "-g", "--goto":
			switch t := next(); t {
			case "ACCEPT":
				r.Action = ActAllow
			case "DROP":
				r.Action = ActDeny
			case "REJECT":
				r.Action = ActReject
			default:
				r.Service = t // a chain: shown as where it jumps
			}
		}
	}
	if r.Proto == "icmp" || r.Proto == "ipv6-icmp" || r.Proto == "icmpv6" {
		r.Ports = ""
	}
	return r
}

// shortHost drops the prefix length of a single address: 1.2.3.4/32.
func shortHost(s string) string {
	if strings.Contains(s, ":") {
		return strings.TrimSuffix(s, "/128")
	}
	return strings.TrimSuffix(s, "/32")
}
