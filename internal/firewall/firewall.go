// Package firewall reads a Linux server's firewall and plans changes to
// it: ufw, firewalld, a hand-written nftables ruleset or iptables rules,
// whichever is in charge. Chains that Docker, libvirt, Kubernetes or
// fail2ban keep are shown and left alone.
//
// Every change is a plan of commands shown before it runs. Plans never
// block the SSH connection in use, and they run under a rollback (see
// rollback.go): the server restores its firewall by itself unless the app
// says, within a minute, that it can still talk to it.
package firewall

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// Backends.
const (
	BackendUFW       = "ufw"
	BackendFirewalld = "firewalld"
	BackendNft       = "nftables"
	BackendIptables  = "iptables"
	BackendNone      = "none"
)

// Rule actions.
const (
	ActAllow  = "allow"
	ActDeny   = "deny" // drop
	ActReject = "reject"
	ActLimit  = "limit" // ufw: allow, rate-limited
	ActOther  = "other" // a jump, a log, anything else
)

// Rule is one rule, read for people. Fields left empty mean "any".
type Rule struct {
	ID      string `json:"id"`  // what deleting it takes; "" when it cannot be deleted here
	Dir     string `json:"dir"` // in, out, fwd
	Action  string `json:"action"`
	Proto   string `json:"proto,omitempty"` // tcp, udp, icmp...
	Ports   string `json:"ports,omitempty"` // 22, 80,443, 8000-8100 (or a service's)
	Service string `json:"service,omitempty"`
	Source  string `json:"source,omitempty"`
	Iface   string `json:"iface,omitempty"`
	Zone    string `json:"zone,omitempty"`
	Family  string `json:"family,omitempty"` // ipv4, ipv6; "" both
	Comment string `json:"comment,omitempty"`
	Text    string `json:"text"`              // as the backend says it
	Where   string `json:"where,omitempty"`   // the chain or table, for raw rulesets
	Runtime string `json:"runtime,omitempty"` // firewalld: "runtime" or "permanent" when only in one
	State   bool   `json:"state,omitempty"`   // matches established/related traffic
}

// Zone is a firewalld zone in use.
type Zone struct {
	Name       string   `json:"name"`
	Default    bool     `json:"default"`
	Target     string   `json:"target"`
	Interfaces []string `json:"interfaces"`
	Sources    []string `json:"sources"`
}

// Managed is a set of chains another program keeps.
type Managed struct {
	By     string   `json:"by"` // docker, libvirt, kubernetes, fail2ban...
	Chains []string `json:"chains"`
}

// Raw is a backend's own listing.
type Raw struct {
	Title string `json:"title"`
	Text  string `json:"text"`
}

// State is a server's firewall.
type State struct {
	Backend   string    `json:"backend"`
	Available []string  `json:"available"` // backends installed
	Enabled   bool      `json:"enabled"`
	Policy    string    `json:"policy"` // incoming default: allow, deny, reject
	Rules     []Rule    `json:"rules"`
	Zones     []Zone    `json:"zones,omitempty"`
	Managed   []Managed `json:"managed"`
	Raw       []Raw     `json:"raw"`
	Notes     []string  `json:"notes"`
	Persist   string    `json:"persist"` // how changes survive a reboot, "" when they do not
	SSHPort   int       `json:"ssh_port"`
	SSHClient string    `json:"ssh_client"`
	OS        string    `json:"os"`
	Version   string    `json:"version"` // changes when the firewall does
	// RolledBack says the server undid a change by itself since.
	RolledBack string `json:"rolled_back,omitempty"`
	// Pending is a rollback still waiting for its confirmation.
	Pending string `json:"pending,omitempty"`

	// What planning needs and the UI does not.
	tools      []string
	ufwVersion [2]int
	ufwAdded   []string
	nftChain   nftChain // the input chain in charge
	nftTables  []string // "family table" of the tables changes may touch
	nftRecent  bool
	iptNft     bool // iptables is the nf_tables variant
	ipt6       bool // ip6tables works
	iptInput   []iptRule
	ipt6Input  []iptRule
	fwdRunning bool
	fwdEnabled bool
	fwdDefault string
	fwdSvc     map[string][]string // service -> ports (22/tcp)
	persist    persistInfo
	init       string
}

// HasTool says whether the server has the command.
func (s *State) HasTool(t string) bool { return slices.Contains(s.tools, t) }

// GatherScript prints the firewall in @@sections. Run it as root.
const GatherScript = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
T=; timeout 5 true 2>/dev/null && T="timeout 20"
echo @@os
sed -n 's/^ID=//p; s/^ID_LIKE=//p' /etc/os-release 2>/dev/null | tr -d '"' | tr '\n' ' '; echo
echo @@tools
for t in ufw firewall-cmd firewall-offline-cmd nft iptables ip6tables iptables-save ip6tables-save iptables-restore ip6tables-restore systemctl rc-service rc-update setsid systemd-run; do command -v $t >/dev/null 2>&1 && echo $t; done
echo @@init
if [ -d /run/systemd/system ]; then echo systemd; elif command -v rc-service >/dev/null 2>&1; then echo openrc; else echo other; fi
if command -v ufw >/dev/null 2>&1; then
  echo @@ufwversion
  $T ufw version 2>/dev/null | head -n1
  echo @@ufwstatus
  $T ufw status verbose 2>&1
  echo @@ufwadded
  $T ufw show added 2>&1
  echo @@ufwdefault
  grep "^DEFAULT_INPUT_POLICY" /etc/default/ufw 2>/dev/null
fi
if command -v firewall-cmd >/dev/null 2>&1; then
  echo @@fwdstate
  $T firewall-cmd --state 2>&1
  echo @@fwdenabled
  if [ -d /run/systemd/system ]; then systemctl is-enabled firewalld 2>/dev/null; else rc-update show default 2>/dev/null | grep -q " firewalld " && echo enabled; fi
  if $T firewall-cmd --state >/dev/null 2>&1; then
    echo @@fwddefault
    $T firewall-cmd --get-default-zone
    echo @@fwdactive
    $T firewall-cmd --get-active-zones
    echo @@fwdzones
    $T firewall-cmd --list-all-zones
    echo @@fwdperm
    $T firewall-cmd --permanent --list-all-zones
  elif command -v firewall-offline-cmd >/dev/null 2>&1; then
    echo @@fwddefault
    $T firewall-offline-cmd --get-default-zone 2>/dev/null
    echo @@fwdperm
    $T firewall-offline-cmd --list-all-zones 2>/dev/null
  fi
  echo @@fwdsvc
  grep -o '<port [^>]*>' /usr/lib/firewalld/services/*.xml /etc/firewalld/services/*.xml 2>/dev/null
fi
if command -v nft >/dev/null 2>&1; then
  echo @@nftversion
  nft --version 2>/dev/null
  echo @@nft
  $T nft -a list ruleset 2>&1
fi
if command -v iptables >/dev/null 2>&1; then
  echo @@iptversion
  iptables -V 2>&1
  echo @@ipt
  iptables -S >/dev/null 2>&1
  $T iptables-save 2>/dev/null
  echo @@ip6t
  ip6tables -S >/dev/null 2>&1 && echo "# ip6tables works"
  $T ip6tables-save 2>/dev/null
fi
echo @@persist
for f in /etc/nftables.conf /etc/sysconfig/nftables.conf /etc/nftables.nft /etc/iptables/rules.v4 /etc/iptables/rules.v6 /etc/sysconfig/iptables /etc/sysconfig/ip6tables /etc/iptables/rules-save /etc/iptables/rules6-save; do [ -f "$f" ] && echo "file $f"; done
[ -d /etc/nftables.d ] && echo "dir /etc/nftables.d"
if [ -d /run/systemd/system ]; then
  for s in nftables netfilter-persistent iptables ip6tables; do [ "$(systemctl is-enabled $s 2>/dev/null)" = enabled ] && echo "service $s"; done
elif command -v rc-update >/dev/null 2>&1; then
  for s in nftables iptables ip6tables; do rc-update show default 2>/dev/null | grep -q "^ *$s " && echo "service $s"; done
fi
echo @@rollback
for d in /run/fw-rollback.*; do [ -d "$d" ] && echo "pending $d"; done
[ -f /run/fw-rollback.last ] && echo "last $(cat /run/fw-rollback.last)"
echo @@end
`

// Parse reads what GatherScript printed. sshConn is $SSH_CONNECTION of
// the session the tool runs on: client IP and port, server IP and port.
func Parse(out, sshConn string) (State, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return State{}, fmt.Errorf("server không trả lời đủ (%s)", lastLine(out))
	}
	s := State{OS: first(sec["os"]), Rules: []Rule{}, Managed: []Managed{}, Raw: []Raw{}, Notes: []string{}, Available: []string{}}
	for _, t := range sec["tools"] {
		if t = strings.TrimSpace(t); t != "" {
			s.tools = append(s.tools, t)
		}
	}
	s.init = first(sec["init"])
	if f := strings.Fields(sshConn); len(f) == 4 {
		s.SSHClient = f[0]
		s.SSHPort, _ = strconv.Atoi(f[3])
	}
	if s.SSHPort == 0 {
		s.SSHPort = 22
	}
	s.persist = parsePersist(sec["persist"])
	for _, l := range sec["rollback"] {
		if v, ok := strings.CutPrefix(l, "pending "); ok {
			s.Pending = strings.TrimSpace(v)
		}
		if v, ok := strings.CutPrefix(l, "last "); ok {
			s.RolledBack = strings.TrimSpace(v)
		}
	}

	// Each backend reads its part; the first one in charge wins.
	ufw := s.HasTool("ufw") && len(sec["ufwstatus"]) > 0
	fwd := s.HasTool("firewall-cmd")
	nft := s.HasTool("nft")
	ipt := s.HasTool("iptables")
	if ufw {
		s.Available = append(s.Available, BackendUFW)
	}
	if fwd {
		s.Available = append(s.Available, BackendFirewalld)
	}
	if nft {
		s.Available = append(s.Available, BackendNft)
	}
	if ipt {
		s.Available = append(s.Available, BackendIptables)
	}

	var nftView, iptView view
	if ipt {
		iptView = s.parseIptables(sec)
	}
	if nft {
		nftView = s.parseNft(sec)
	}
	ufwOn := ufw && s.parseUFWState(sec)
	fwdOn := fwd && strings.TrimSpace(first(sec["fwdstate"])) == "running"
	s.fwdRunning = fwdOn
	switch {
	case ufwOn:
		s.Backend = BackendUFW
	case fwdOn:
		s.Backend = BackendFirewalld
	case nftView.on:
		s.Backend = BackendNft
	case iptView.on:
		s.Backend = BackendIptables
	case ufw:
		s.Backend = BackendUFW // installed, off: turning it on is the way
	case fwd && len(sec["fwdperm"]) > 0:
		s.Backend = BackendFirewalld
	default:
		s.Backend = BackendNone
	}

	switch s.Backend {
	case BackendUFW:
		s.parseUFW(sec)
	case BackendFirewalld:
		s.parseFirewalld(sec)
	case BackendNft:
		s.Rules, s.Enabled, s.Policy = nftView.rules, true, nftView.policy
	case BackendIptables:
		s.Rules, s.Enabled, s.Policy = iptView.rules, true, iptView.policy
	case BackendNone:
		s.Policy = ActAllow
		// Rules that do not filter (a jump, a log) are still shown.
		s.Rules = append(nftView.rules, iptView.rules...)
	}
	if s.Rules == nil {
		s.Rules = []Rule{}
	}
	// The backend in charge is not "another program".
	s.Managed = slices.DeleteFunc(s.Managed, func(m Managed) bool { return m.By == s.Backend })

	// The listings, as each tool gives them.
	addRaw := func(title string, lines []string) {
		text := strings.TrimRight(strings.Join(lines, "\n"), "\n ")
		if strings.TrimSpace(text) != "" {
			s.Raw = append(s.Raw, Raw{Title: title, Text: text})
		}
	}
	if ufw {
		addRaw("ufw status verbose", sec["ufwstatus"])
	}
	if fwd {
		if len(sec["fwdzones"]) > 0 {
			addRaw("firewall-cmd --list-all-zones", sec["fwdzones"])
		} else {
			addRaw("firewall-offline-cmd --list-all-zones", sec["fwdperm"])
		}
	}
	if nft {
		addRaw("nft list ruleset", sec["nft"])
	}
	if ipt {
		addRaw("iptables-save", sec["ipt"])
		addRaw("ip6tables-save", slices.DeleteFunc(slices.Clone(sec["ip6t"]), func(l string) bool { return l == "# ip6tables works" }))
	}
	s.Persist = s.persistWord()
	if s.Backend == BackendNone && len(s.Available) == 0 {
		s.Notes = append(s.Notes, "Server không có ufw, firewalld, nftables hay iptables: cài một trong số đó trước (ví dụ apk add nftables, apt install ufw).")
	}

	h := sha256.New()
	for _, k := range []string{"ufwstatus", "ufwadded", "fwdstate", "fwdzones", "fwdperm", "nft", "ipt", "ip6t", "persist"} {
		fmt.Fprintf(h, "@@%s\n", k)
		for _, l := range sec[k] {
			// Counters move on their own.
			fmt.Fprintln(h, counterRE.ReplaceAllString(iptCounterRE.ReplaceAllString(l, ""), ""))
		}
	}
	s.Version = hex.EncodeToString(h.Sum(nil))[:16]
	return s, nil
}

// Helpers shared with sysinfo's parsers.

func sections(out string) map[string][]string {
	sec := map[string][]string{}
	cur := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if name, ok := strings.CutPrefix(l, "@@"); ok && name != "" && !strings.ContainsAny(name, " \t") {
			cur = name
			if _, seen := sec[cur]; !seen {
				sec[cur] = nil
			}
			continue
		}
		if cur != "" {
			sec[cur] = append(sec[cur], l)
		}
	}
	return sec
}

func first(l []string) string {
	for _, s := range l {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

// managedBy says which program keeps a chain or table, "" for none.
func managedBy(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "docker"):
		return "docker"
	case strings.HasPrefix(n, "libvirt"):
		return "libvirt"
	case strings.HasPrefix(n, "kube-") || strings.HasPrefix(n, "cni-") || strings.HasPrefix(n, "cali-") ||
		strings.HasPrefix(n, "flannel") || strings.HasPrefix(n, "weave") || strings.HasPrefix(n, "cilium"):
		return "kubernetes"
	case strings.HasPrefix(n, "f2b-") || strings.HasPrefix(n, "fail2ban"):
		return "fail2ban"
	case strings.HasPrefix(n, "ts-") || strings.HasPrefix(n, "tailscale"):
		return "tailscale"
	case strings.HasPrefix(n, "ufw"):
		return "ufw"
	case n == "firewalld" || strings.HasPrefix(n, "firewalld"):
		return "firewalld"
	case strings.HasPrefix(n, "crowdsec"):
		return "crowdsec"
	}
	return ""
}

func (s *State) addManaged(by, chain string) {
	for i := range s.Managed {
		if s.Managed[i].By == by {
			if !slices.Contains(s.Managed[i].Chains, chain) {
				s.Managed[i].Chains = append(s.Managed[i].Chains, chain)
			}
			return
		}
	}
	s.Managed = append(s.Managed, Managed{By: by, Chains: []string{chain}})
}

// covers says whether source (an address or prefix, "" for any) includes ip.
func covers(source, ip string) bool {
	if source == "" || strings.EqualFold(source, "anywhere") {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	if p, err := netip.ParsePrefix(source); err == nil {
		return p.Contains(a.Unmap())
	}
	if b, err := netip.ParseAddr(source); err == nil {
		return b.Unmap() == a.Unmap()
	}
	return false
}

// portIn says whether port p is in a ports field: "", "22", "80,443",
// "8000-8100", "8000:8100".
func portIn(ports string, p int) bool {
	if ports == "" {
		return true
	}
	for _, part := range strings.FieldsFunc(ports, func(r rune) bool { return r == ',' || r == ' ' }) {
		lo, hi, ok := strings.Cut(strings.ReplaceAll(part, ":", "-"), "-")
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		if err1 != nil {
			continue
		}
		b := a
		if ok {
			if v, err := strconv.Atoi(strings.TrimSpace(hi)); err == nil {
				b = v
			}
		}
		if p >= a && p <= b {
			return true
		}
	}
	return false
}
