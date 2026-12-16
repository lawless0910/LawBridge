package firewall

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// nftables written by hand (or by this tool, in table inet host_filter):
// the rules of the base chains, read from "nft -a list ruleset". Tables
// that firewalld keeps, chains Docker and the like keep, and the tables
// iptables-nft makes are not this backend's.

// OwnTable is the table the tool makes when a server has no firewall and
// only nftables: a generic name, nothing about the app.
const OwnTable = "host_filter"

type nftChain struct {
	Family, Table, Name string
	Hook, Policy        string
	Base                bool
	Rules               []nftRule
}

type nftRule struct {
	Handle int
	Text   string
}

var (
	nftTableRE  = regexp.MustCompile(`^table (\S+) (\S+) \{`)
	nftChainRE  = regexp.MustCompile(`^chain (\S+) \{`)
	nftBlockRE  = regexp.MustCompile(`^(set|map|flowtable|counter|quota|limit|ct helper|ct timeout|ct expectation|secmark|synproxy|tunnel)\b.*\{$`)
	nftHandleRE = regexp.MustCompile(`\s*# handle (\d+)$`)
	nftTypeRE   = regexp.MustCompile(`^type (\S+) hook (\S+)(?: device \S+)? priority ([^;]+);(?: policy (\w+);)?`)
	counterRE   = regexp.MustCompile(`counter packets \d+ bytes \d+`)
	nftVerRE    = regexp.MustCompile(`v(\d+)\.(\d+)(?:\.(\d+))?`)
)

// parseNftRuleset reads "nft -a list ruleset" into its chains.
func parseNftRuleset(lines []string) []nftChain {
	var chains []nftChain
	var fam, table string
	var cur *nftChain
	other := 0 // depth inside a set, map...
	for _, raw := range lines {
		l := strings.TrimSpace(raw)
		if other > 0 {
			other += strings.Count(l, "{") - strings.Count(l, "}")
			continue
		}
		hl := nftHandleRE.ReplaceAllString(l, "")
		switch {
		case l == "":
		case nftTableRE.MatchString(hl):
			m := nftTableRE.FindStringSubmatch(hl)
			fam, table = m[1], m[2]
		case nftChainRE.MatchString(hl) && table != "":
			m := nftChainRE.FindStringSubmatch(hl)
			chains = append(chains, nftChain{Family: fam, Table: table, Name: m[1]})
			cur = &chains[len(chains)-1]
		case nftBlockRE.MatchString(hl):
			other = 1
		case l == "}":
			if cur != nil {
				cur = nil
			} else {
				fam, table = "", ""
			}
		case cur != nil && strings.HasPrefix(l, "type "):
			if m := nftTypeRE.FindStringSubmatch(l); m != nil {
				cur.Base = true
				cur.Hook = m[2]
				cur.Policy = m[4]
				if cur.Policy == "" {
					cur.Policy = "accept"
				}
			}
		case cur != nil:
			r := nftRule{Text: strings.TrimSpace(counterRE.ReplaceAllString(hl, "counter"))}
			if m := nftHandleRE.FindStringSubmatch(l); m != nil {
				r.Handle, _ = strconv.Atoi(m[1])
			}
			cur.Rules = append(cur.Rules, r)
		}
	}
	return chains
}

// iptCompat says whether a chain is one iptables-nft made.
func iptCompat(c nftChain) bool {
	if c.Family != "ip" && c.Family != "ip6" {
		return false
	}
	switch c.Table {
	case "filter", "nat", "mangle", "raw", "security":
		return c.Name == strings.ToUpper(c.Name)
	}
	return false
}

// view is what one raw backend says: its rules, whether it filters
// incoming traffic and the incoming default.
type view struct {
	rules  []Rule
	on     bool
	policy string
}

func (s *State) parseNft(sec map[string][]string) view {
	if m := nftVerRE.FindStringSubmatch(first(sec["nftversion"])); m != nil {
		maj, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		s.nftRecent = maj > 0 || min >= 9
	}
	var v view
	best, bestScore := -1, -1
	chains := parseNftRuleset(sec["nft"])
	for i, c := range chains {
		if by := managedBy(c.Table); by != "" {
			s.addManaged(by, c.Family+" "+c.Table)
			continue
		}
		if s.iptNft && iptCompat(c) {
			continue // iptables' own, read as iptables
		}
		if by := managedBy(c.Name); by != "" {
			s.addManaged(by, c.Family+" "+c.Table+" "+c.Name)
			continue
		}
		if t := c.Family + " " + c.Table; !slices.Contains(s.nftTables, t) {
			s.nftTables = append(s.nftTables, t)
		}
		dir := map[string]string{"input": "in", "output": "out", "forward": "fwd"}[c.Hook]
		if !c.Base || dir == "" {
			continue
		}
		filtering := c.Policy == "drop"
		for _, r := range c.Rules {
			x := nftReadRule(r.Text)
			x.Dir = dir
			x.Where = c.Family + " " + c.Table + " " + c.Name
			if r.Handle > 0 {
				x.ID = "nft|" + c.Family + "|" + c.Table + "|" + c.Name + "|" + strconv.Itoa(r.Handle)
			}
			if x.Action == ActDeny || x.Action == ActReject {
				filtering = true
			}
			v.rules = append(v.rules, x)
		}
		if c.Hook != "input" {
			continue
		}
		// The chain changes go to: one that filters, in an inet table,
		// the tool's own table first.
		score := 0
		if filtering {
			score += 4
			v.on = true
		}
		if c.Family == "inet" {
			score += 2
		}
		if c.Table == OwnTable {
			score++
		}
		if score > bestScore {
			best, bestScore = i, score
		}
	}
	v.policy = ActAllow
	if best >= 0 {
		s.nftChain = chains[best]
		if s.nftChain.Policy == "drop" {
			v.policy = ActDeny
		}
	}
	return v
}

var (
	nftPortRE    = regexp.MustCompile(`\b(tcp|udp|th|sctp) dport (\{[^}]*\}|\S+)`)
	nftL4RE      = regexp.MustCompile(`meta l4proto (\{[^}]*\}|\S+)`)
	nftSrcRE     = regexp.MustCompile(`\b(ip6?) saddr (!= )?(\{[^}]*\}|\S+)`)
	nftIfaceRE   = regexp.MustCompile(`\biif(?:name)? (?:!= )?"?([^"\s]+)"?`)
	nftCommentRE = regexp.MustCompile(`comment "((?:[^"\\]|\\.)*)"`)
	nftVerdictRE = regexp.MustCompile(`\b(accept|drop|reject|jump|goto|return|queue)\b`)
)

// nftReadRule reads a rule's text for people.
func nftReadRule(t string) Rule {
	r := Rule{Text: t, Action: ActOther}
	body := nftCommentRE.ReplaceAllString(t, "")
	if m := nftCommentRE.FindStringSubmatch(t); m != nil {
		r.Comment = m[1]
	}
	if m := nftPortRE.FindStringSubmatch(body); m != nil {
		if m[1] != "th" {
			r.Proto = m[1]
		}
		r.Ports = cleanSet(m[2])
	}
	if m := nftL4RE.FindStringSubmatch(body); m != nil && r.Proto == "" {
		r.Proto = cleanSet(m[1])
	}
	if m := nftSrcRE.FindStringSubmatch(body); m != nil {
		r.Source = cleanSet(m[3])
		if m[2] != "" {
			r.Source = "!" + r.Source
		}
		r.Family = map[string]string{"ip": "ipv4", "ip6": "ipv6"}[m[1]]
	}
	if m := nftIfaceRE.FindStringSubmatch(body); m != nil {
		r.Iface = m[1]
	}
	if strings.Contains(body, "ct state") && (strings.Contains(body, "established") || strings.Contains(body, "related")) {
		r.State = true
	}
	if m := nftVerdictRE.FindAllStringSubmatch(body, -1); m != nil {
		switch m[len(m)-1][1] {
		case "accept":
			r.Action = ActAllow
		case "drop":
			r.Action = ActDeny
		case "reject":
			r.Action = ActReject
		}
	}
	if strings.Contains(body, "limit rate") && r.Action == ActAllow {
		r.Action = ActLimit
	}
	return r
}

func cleanSet(s string) string {
	s = strings.Trim(s, "{} ")
	s = strings.ReplaceAll(s, " ", "")
	return s
}
