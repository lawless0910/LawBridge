package netcfg

import (
	"fmt"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
)

// systemd-networkd keeps its configuration in .network files, which give
// a link its addresses, routes and place in a bond, bridge or VLAN, and
// .netdev files, which create virtual devices. They live in
// /etc/systemd/network, with read-only ones in /run and /usr/lib that a
// file of the same name in /etc overrides. A link is configured by the
// first .network file, in name order over all the folders, whose [Match]
// fits it.
//
// Files the tool changes are edited key by key: comments, sections and
// keys it does not know stay. An interface configured by a file shared
// with others (Name=en*) or one outside /etc gets a file of its own in
// /etc, copied from that one and named to come first. networkd does not
// change a bond or VLAN that exists; one whose device settings change is
// deleted and made anew, as with netplan.

const ndEtc = "/etc/systemd/network/"

// ndDirs are the folders networkd reads, the overriding ones first.
var ndDirs = []string{ndEtc, "/run/systemd/network/", "/usr/local/lib/systemd/network/", "/usr/lib/systemd/network/", "/lib/systemd/network/"}

// ndActivation is the first systemd with ActivationPolicy=, which keeps
// a card shut down.
const ndActivation = 248

type ndLine struct {
	raw      string
	key, val string // key "" for comments and blank lines
}

type ndSection struct {
	name    string
	raw     string // the header as read; "" for a new section
	lines   []*ndLine
	touched bool
}

type ndFile struct {
	path, base string
	etc        bool
	old        []byte
	head       []*ndLine // before the first section
	secs       []*ndSection
	dirty      bool
	isNew      bool
	gone       bool
}

func parseND(p string, data []byte) *ndFile {
	f := &ndFile{path: p, base: path.Base(p), etc: strings.HasPrefix(p, ndEtc), old: data}
	var cur *ndSection
	for _, l := range splitLines(string(data)) {
		l = strings.TrimRight(l, "\r")
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
			cur = &ndSection{name: strings.TrimSpace(t[1 : len(t)-1]), raw: l}
			f.secs = append(f.secs, cur)
			continue
		}
		ln := &ndLine{raw: l}
		if t != "" && t[0] != '#' && t[0] != ';' {
			if k, v, ok := strings.Cut(t, "="); ok {
				ln.key, ln.val = strings.TrimSpace(k), strings.TrimSpace(v)
			}
		}
		if cur == nil {
			f.head = append(f.head, ln)
		} else {
			cur.lines = append(cur.lines, ln)
		}
	}
	return f
}

// copyAs is a new file at p with f's content.
func (f *ndFile) copyAs(p string) *ndFile {
	c := parseND(p, f.old)
	c.old, c.isNew, c.dirty = nil, true, true
	return c
}

func (f *ndFile) sections(name string) []*ndSection {
	var out []*ndSection
	for _, s := range f.secs {
		if s.name == name {
			out = append(out, s)
		}
	}
	return out
}

// values lists every value of key in the sections called sec. An empty
// assignment resets the list, as networkd reads it.
func (f *ndFile) values(sec, key string) []string {
	var out []string
	for _, s := range f.sections(sec) {
		for _, l := range s.lines {
			if l.key == key {
				if l.val == "" {
					out = nil
				} else {
					out = append(out, l.val)
				}
			}
		}
	}
	return out
}

// value is the last value of key in the sections called sec.
func (f *ndFile) value(sec, key string) string {
	if v := f.values(sec, key); len(v) > 0 {
		return v[len(v)-1]
	}
	return ""
}

func secValue(s *ndSection, key string) string {
	v := ""
	for _, l := range s.lines {
		if l.key == key {
			v = l.val
		}
	}
	return v
}

// setValues replaces the key's lines in the sections called sec with one
// line a value, where the first one was; when there was none, at the end
// of the first such section, made if needed. No values deletes the key.
func (f *ndFile) setValues(sec, key string, vals []string) {
	var at *ndSection
	pos := -1
	for _, s := range f.sections(sec) {
		var keep []*ndLine
		for _, l := range s.lines {
			if l.key == key {
				if at == nil {
					at, pos = s, len(keep)
				}
				s.touched = true
				continue
			}
			keep = append(keep, l)
		}
		s.lines = keep
	}
	f.dirty = true
	if len(vals) == 0 {
		return
	}
	if at == nil {
		if ss := f.sections(sec); len(ss) > 0 {
			at = ss[0]
		} else {
			at = f.addSection(sec)
		}
		pos = len(at.lines)
		for pos > 0 && at.lines[pos-1].key == "" && strings.TrimSpace(at.lines[pos-1].raw) == "" {
			pos-- // before the blank line that ends the section
		}
	}
	var add []*ndLine
	for _, v := range vals {
		add = append(add, &ndLine{key: key, val: v})
	}
	at.lines = slices.Insert(at.lines, pos, add...)
	at.touched = true
}

func (f *ndFile) setValue(sec, key, val string) {
	if val == "" {
		f.setValues(sec, key, nil)
	} else {
		f.setValues(sec, key, []string{val})
	}
}

var ndSectionRank = map[string]int{"Match": 0, "NetDev": 0, "Link": 1, "Network": 2, "Address": 3, "Route": 4}

// addSection adds an empty section where it usually goes: [Link] after
// [Match], [Network] after that, [Route] at the end.
func (f *ndFile) addSection(name string) *ndSection {
	s := &ndSection{name: name, touched: true}
	r, ok := ndSectionRank[name]
	if !ok {
		r = 5
	}
	at := len(f.secs)
	for k := len(f.secs) - 1; k >= 0; k-- {
		if rk, ok := ndSectionRank[f.secs[k].name]; ok && rk > r {
			at = k
		} else {
			break
		}
	}
	f.secs = slices.Insert(f.secs, at, s)
	f.dirty = true
	return s
}

func (f *ndFile) dropSection(s *ndSection) {
	f.secs = slices.DeleteFunc(f.secs, func(x *ndSection) bool { return x == s })
	f.dirty = true
}

// tidy drops the sections an edit left without a key.
func (f *ndFile) tidy() {
	f.secs = slices.DeleteFunc(f.secs, func(s *ndSection) bool {
		if !s.touched || s.name == "Match" || s.name == "NetDev" {
			return false
		}
		for _, l := range s.lines {
			if strings.TrimSpace(l.raw) != "" || l.key != "" {
				return false
			}
		}
		return true
	})
}

func (f *ndFile) render() string {
	var out []string
	for _, l := range f.head {
		out = append(out, l.raw)
	}
	for i, s := range f.secs {
		if (s.raw == "" || (i > 0 && f.secs[i-1].raw == "")) && len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
			out = append(out, "")
		}
		if s.raw != "" {
			out = append(out, s.raw)
		} else {
			out = append(out, "["+s.name+"]")
		}
		for _, l := range s.lines {
			if l.raw == "" && l.key != "" {
				out = append(out, l.key+"="+l.val)
			} else {
				out = append(out, l.raw)
			}
		}
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// ndNet is what a .network file says about one interface.
type ndNet struct {
	f            Iface // the IP settings, MTU, Down and Kept
	bond, bridge string
	vlans        []string
	primary      bool
	extraDNS     []string // DNS with a port, interface or name; kept
	extraDomains []string // routing-only domains (~example.com); kept
}

// Keys of [Network] the tool edits.
var ndNetManaged = []string{"DHCP", "Address", "Gateway", "DNS", "Domains", "Bond", "Bridge", "VLAN", "PrimarySlave"}

func ndBool(s string) bool {
	switch strings.ToLower(s) {
	case "yes", "true", "1", "on", "y":
		return true
	}
	return false
}

func ndDHCP(s string) (v4, v6 bool) {
	switch strings.ToLower(s) {
	case "ipv4", "v4":
		return true, false
	case "ipv6", "v6":
		return false, true
	case "both":
		return true, true
	}
	b := ndBool(s)
	return b, b
}

// ndRoute reads a [Route] section the tool can edit: Destination,
// Gateway and Metric only. def says it is a default route.
func ndRoute(s *ndSection) (rt Route, def, ok bool) {
	for _, l := range s.lines {
		switch l.key {
		case "":
		case "Destination":
			rt.To = l.val
		case "Gateway":
			rt.Via = l.val
		case "Metric":
			var err error
			if rt.Metric, err = strconv.Atoi(l.val); err != nil {
				return rt, false, false
			}
		default:
			return rt, false, false
		}
	}
	if rt.Via == "" {
		return rt, false, false
	}
	if _, err := netip.ParseAddr(rt.Via); err != nil {
		return rt, false, false
	}
	def = rt.To == "" || rt.To == "0.0.0.0/0" || rt.To == "::/0"
	if def {
		return rt, true, rt.Metric == 0
	}
	if !strings.Contains(rt.To, "/") {
		if a, err := netip.ParseAddr(rt.To); err == nil {
			rt.To = netip.PrefixFrom(a, a.BitLen()).String()
		}
	}
	if p, err := netip.ParsePrefix(rt.To); err != nil {
		return rt, false, false
	} else {
		rt.To = p.String()
	}
	return rt, false, true
}

func ndParseNet(file *ndFile) ndNet {
	var n ndNet
	f := &n.f
	f.DHCP4, f.DHCP6 = ndDHCP(file.value("Network", "DHCP"))
	f.Addrs = append(f.Addrs, file.values("Network", "Address")...)
	for _, s := range file.sections("Address") {
		if a := secValue(s, "Address"); a != "" {
			f.Addrs = append(f.Addrs, a)
		}
	}
	for i, a := range f.Addrs {
		if p, err := netip.ParsePrefix(a); err == nil {
			f.Addrs[i] = p.String()
		}
	}
	kept := 0
	gw := func(v string) {
		a, err := netip.ParseAddr(v)
		switch {
		case err != nil:
			kept++
		case a.Is4() && f.Gateway4 == "":
			f.Gateway4 = v
		case !a.Is4() && f.Gateway6 == "":
			f.Gateway6 = v
		default:
			kept++
		}
	}
	for _, g := range file.values("Network", "Gateway") {
		gw(g)
	}
	for _, s := range file.sections("Route") {
		rt, def, ok := ndRoute(s)
		switch {
		case !ok:
			kept++
		case def:
			gw(rt.Via)
		default:
			f.Routes = append(f.Routes, rt)
		}
	}
	if kept > 0 {
		f.Kept = append(f.Kept, fmt.Sprintf("%d route nâng cao", kept))
	}
	for _, v := range file.values("Network", "DNS") {
		for _, d := range strings.Fields(v) {
			if _, err := netip.ParseAddr(d); err == nil {
				f.DNS = append(f.DNS, d)
			} else {
				n.extraDNS = append(n.extraDNS, d)
			}
		}
	}
	if len(n.extraDNS) > 0 {
		f.Kept = append(f.Kept, "DNS: "+strings.Join(n.extraDNS, " "))
	}
	for _, v := range file.values("Network", "Domains") {
		for _, d := range strings.Fields(v) {
			if strings.HasPrefix(d, "~") {
				n.extraDomains = append(n.extraDomains, d)
			} else {
				f.Search = append(f.Search, d)
			}
		}
	}
	if len(n.extraDomains) > 0 {
		f.Kept = append(f.Kept, "Domains: "+strings.Join(n.extraDomains, " "))
	}
	f.MTU, _ = strconv.Atoi(file.value("Link", "MTUBytes"))
	switch ap := file.value("Link", "ActivationPolicy"); ap {
	case "":
	case "down", "always-down":
		f.Down = true
	default:
		f.Kept = append(f.Kept, "ActivationPolicy="+ap)
	}
	n.bond, n.bridge = file.value("Network", "Bond"), file.value("Network", "Bridge")
	for _, v := range file.values("Network", "VLAN") {
		n.vlans = append(n.vlans, strings.Fields(v)...)
	}
	n.primary = ndBool(file.value("Network", "PrimarySlave"))
	seen := map[string]bool{}
	for _, s := range file.secs {
		for _, l := range s.lines {
			if l.key == "" {
				continue
			}
			managed := false
			switch s.name {
			case "Match":
				managed = l.key == "Name"
			case "Network":
				managed = slices.Contains(ndNetManaged, l.key)
			case "Link":
				managed = l.key == "MTUBytes" || l.key == "ActivationPolicy"
			case "Address":
				managed = l.key == "Address"
			case "Route":
				managed = true // counted above
			}
			if k := s.name + ": " + l.key; !managed && !seen[k] {
				seen[k] = true
				f.Kept = append(f.Kept, k)
			}
		}
	}
	return n
}

// ndNetdev keys the tool edits, by section, and the kernel names of the
// bonding options only some modes use (see bondOnly).
var ndBondKnown = []string{"Mode", "MIIMonitorSec", "LACPTransmitRate", "TransmitHashPolicy", "UpDelaySec", "DownDelaySec", "MinLinks", "FailOverMACPolicy"}

var ndBondKernel = map[string]string{
	"LACPTransmitRate": "lacp_rate", "AdSelect": "ad_select", "MinLinks": "min_links", "AdActorSystemPriority": "ad_actor_sys_prio",
	"AdActorSystem": "ad_actor_system", "AdUserPortKey": "ad_user_port_key", "TransmitHashPolicy": "xmit_hash_policy",
	"PrimaryReselectPolicy": "primary_reselect", "FailOverMACPolicy": "fail_over_mac", "PacketsPerSlave": "packets_per_slave",
	"LearnPacketIntervalSec": "lp_interval", "DynamicTransmitLoadBalancing": "tlb_dynamic_lb", "ARPIntervalSec": "arp_interval",
	"ARPIPTargets": "arp_ip_target", "ARPValidate": "arp_validate", "ARPAllTargets": "arp_all_targets", "ARPMissedMax": "arp_missed_max",
}

var ndKinds = map[string]Kind{"bond": Bond, "vlan": VLAN, "bridge": Bridge}

// ndMs reads a systemd time span in milliseconds: "100ms", "1s", "0.5";
// a bare number is seconds.
func ndMs(s string) int {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && (s[i] >= '0' && s[i] <= '9' || s[i] == '.') {
		i++
	}
	v, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || v < 0 {
		return 0
	}
	mult := map[string]float64{"": 1000, "s": 1000, "sec": 1000, "second": 1000, "seconds": 1000, "ms": 1, "msec": 1,
		"us": 0.001, "usec": 0.001, "m": 60000, "min": 60000, "minute": 60000, "minutes": 60000}[strings.TrimSpace(s[i:])]
	return int(v*mult + 0.5)
}

func ndSpan(ms int) string {
	if ms == 0 {
		return ""
	}
	return strconv.Itoa(ms) + "ms"
}

// ndDevice reads the device settings of a .netdev into f.
func ndDevice(file *ndFile, f *Iface) {
	known := map[string][]string{"NetDev": {"Name", "Kind", "MTUBytes"}}
	switch f.Kind {
	case Bond:
		f.BondMode = first(file.value("Bond", "Mode"), "balance-rr")
		f.BondMiimon = ndMs(file.value("Bond", "MIIMonitorSec"))
		f.BondLACP = file.value("Bond", "LACPTransmitRate")
		f.BondHash = file.value("Bond", "TransmitHashPolicy")
		f.BondUpDelay = ndMs(file.value("Bond", "UpDelaySec"))
		f.BondDownDelay = ndMs(file.value("Bond", "DownDelaySec"))
		f.BondMinLinks, _ = strconv.Atoi(file.value("Bond", "MinLinks"))
		f.BondFailMAC = file.value("Bond", "FailOverMACPolicy")
		known["Bond"] = ndBondKnown
	case VLAN:
		f.VLANID, _ = strconv.Atoi(file.value("VLAN", "Id"))
		known["VLAN"] = []string{"Id"}
	case Bridge:
		f.STP = ndBool(file.value("Bridge", "STP"))
		known["Bridge"] = []string{"STP"}
	}
	if f.MTU == 0 {
		f.MTU, _ = strconv.Atoi(file.value("NetDev", "MTUBytes"))
	}
	seen := map[string]bool{}
	for _, s := range file.secs {
		for _, l := range s.lines {
			if k := s.name + ": " + l.key; l.key != "" && !slices.Contains(known[s.name], l.key) && !seen[k] {
				seen[k] = true
				f.Kept = append(f.Kept, k)
			}
		}
	}
}

type ndState struct {
	files   []*ndFile // the ones networkd reads, one a name; new ones join
	nets    []*ndFile // .network files, in the order networkd tries them
	devs    map[string]*ndFile
	devKind map[string]string
	links   []Link
	eff     map[string]*ndFile // interface: the .network that configures it
	order   []string
	have    map[string]Iface
	notes   []string
	ver     int // systemd version, 0 when unknown
}

// readNetworkd reads networkd's files. Of files with the same name, the
// one in the first folder of ndDirs counts; an empty one (or a link to
// /dev/null) hides the others.
func readNetworkd(files map[string]File, links []Link, ver int) *ndState {
	n := &ndState{devs: map[string]*ndFile{}, devKind: map[string]string{}, links: links, eff: map[string]*ndFile{}, have: map[string]Iface{}, ver: ver}
	taken := map[string]bool{}
	for _, d := range ndDirs {
		var paths []string
		for p := range files {
			if strings.HasPrefix(p, d) && !strings.Contains(p[len(d):], "/") && (strings.HasSuffix(p, ".network") || strings.HasSuffix(p, ".netdev")) {
				paths = append(paths, p)
			}
		}
		slices.Sort(paths)
		for _, p := range paths {
			base := path.Base(p)
			if taken[base] {
				continue
			}
			taken[base] = true
			if strings.TrimSpace(string(files[p].Data)) == "" {
				continue // masked
			}
			n.files = append(n.files, parseND(p, files[p].Data))
		}
	}
	slices.SortFunc(n.files, func(a, b *ndFile) int { return strings.Compare(a.base, b.base) })
	for _, f := range n.files {
		if strings.HasSuffix(f.base, ".network") {
			n.nets = append(n.nets, f)
			continue
		}
		name, kind := f.value("NetDev", "Name"), f.value("NetDev", "Kind")
		if name == "" || n.devs[name] != nil {
			continue
		}
		n.devs[name], n.devKind[name] = f, kind
		if _, ok := ndKinds[kind]; !ok && kind != "dummy" {
			n.notes = append(n.notes, fmt.Sprintf("%s tạo %s loại %q: công cụ không sửa loại này, giữ nguyên.", f.path, name, kind))
		}
	}
	add := func(name string, kind Kind) {
		if !slices.Contains(n.order, name) {
			n.order = append(n.order, name)
			n.have[name] = Iface{Name: name, Kind: kind}
		}
	}
	for _, l := range links {
		k := l.Kind
		if dk, ok := ndKinds[n.devKind[l.Name]]; ok {
			k = dk
		}
		if k != Ethernet && k != Bond && k != VLAN && k != Bridge {
			continue
		}
		if f := n.match(l.Name, &l); f != nil {
			n.eff[l.Name] = f
			add(l.Name, k)
		} else if _, ok := ndKinds[n.devKind[l.Name]]; ok {
			add(l.Name, k)
		}
	}
	for _, f := range n.files { // devices not there now
		name := f.value("NetDev", "Name")
		if k, ok := ndKinds[n.devKind[name]]; ok && n.devs[name] == f && !n.isLink(name) {
			if nf := n.match(name, nil); nf != nil {
				n.eff[name] = nf
			}
			add(name, k)
		}
	}
	for _, f := range n.nets { // configuration for a card not there now; not the defaults in /usr/lib
		names := f.values("Match", "Name")
		if !strings.HasPrefix(f.path, ndEtc) && !strings.HasPrefix(f.path, "/run/") || len(names) != 1 || strings.ContainsAny(names[0], "*?[! ") || n.isLink(names[0]) || n.eff[names[0]] != nil {
			continue
		}
		if n.match(names[0], nil) == f {
			n.eff[names[0]] = f
			add(names[0], Ethernet)
		}
	}
	for _, name := range n.order {
		n.have[name] = n.iface(name, n.have[name].Kind)
	}
	return n
}

func (n *ndState) isLink(name string) bool {
	return slices.ContainsFunc(n.links, func(l Link) bool { return l.Name == name })
}

func (n *ndState) link(name string) *Link {
	for i := range n.links {
		if n.links[i].Name == name {
			return &n.links[i]
		}
	}
	return nil
}

// match is the .network networkd gives the interface: the first whose
// [Match] fits. l is nil for an interface not there now: only its name
// is known. Conditions the tool cannot check count as met.
func (n *ndState) match(name string, l *Link) *ndFile {
	for _, f := range n.nets {
		if n.fits(f, name, l) {
			return f
		}
	}
	return nil
}

func (n *ndState) fits(f *ndFile, name string, l *Link) bool {
	var lists = map[string][]string{}
	for _, s := range f.sections("Match") {
		for _, ln := range s.lines {
			if ln.key == "" {
				continue
			}
			if ln.val == "" {
				delete(lists, ln.key)
				continue
			}
			lists[ln.key] = append(lists[ln.key], ln.val)
		}
	}
	for key, vals := range lists {
		var subject string
		known := true
		switch key {
		case "Name", "OriginalName":
			subject = name
		case "MACAddress", "PermanentMACAddress":
			if l == nil {
				return false
			}
			subject = strings.ToLower(l.MAC)
		case "Type":
			subject = map[Kind]string{Ethernet: "ether", Bond: "bond", VLAN: "vlan", Bridge: "bridge", Wifi: "wlan", Loopback: "loopback"}[n.kindOf(name, l)]
		case "Kind":
			subject = n.devKind[name]
			if subject == "" && l != nil {
				subject = map[Kind]string{Bond: "bond", VLAN: "vlan", Bridge: "bridge"}[l.Kind]
				if l.Kind == Ethernet && strings.HasPrefix(l.Detail, "dummy") {
					subject = "dummy"
				} else if l.Kind == Other {
					subject = l.Detail
				}
			}
		default:
			known = false
		}
		if known && !ndListMatch(vals, subject) {
			return false
		}
	}
	return true
}

func (n *ndState) kindOf(name string, l *Link) Kind {
	if k, ok := ndKinds[n.devKind[name]]; ok {
		return k
	}
	if l != nil {
		return l.Kind
	}
	return Ethernet
}

// ndListMatch matches s against a [Match] list: globs split by spaces,
// the whole list negated by a leading "!".
func ndListMatch(vals []string, s string) bool {
	neg := false
	var pats []string
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "!") {
			neg, v = true, strings.TrimPrefix(v, "!")
		}
		pats = append(pats, strings.Fields(v)...)
	}
	hit := false
	for _, p := range pats {
		if ok, _ := path.Match(strings.ToLower(p), strings.ToLower(s)); ok {
			hit = true
		}
	}
	return hit != neg
}

// owns reports whether f is name's own file in /etc: [Match] Name= that
// one name.
func (f *ndFile) owns(name string) bool {
	names := f.values("Match", "Name")
	return len(names) == 1 && names[0] == name
}

func (n *ndState) net(name string) ndNet {
	if f := n.eff[name]; f != nil {
		return ndParseNet(f)
	}
	return ndNet{}
}

func (n *ndState) iface(name string, kind Kind) Iface {
	f := Iface{Name: name, Kind: kind}
	if file := n.eff[name]; file != nil {
		nn := ndParseNet(file)
		f = nn.f
		f.Name, f.Kind = name, kind
		switch {
		case !file.etc:
			f.Kept = append([]string{"file chỉ đọc " + file.path + " (sửa thì tạo bản trong " + ndEtc + ")"}, f.Kept...)
		case !file.owns(name):
			f.Kept = append([]string{"cấu hình chung " + file.path + " (sửa thì tạo file riêng)"}, f.Kept...)
		}
	}
	if dev := n.devs[name]; dev != nil && ndKinds[n.devKind[name]] == kind {
		ndDevice(dev, &f)
	}
	if kind == Bond || kind == Bridge {
		for _, m := range n.order {
			nn := n.net(m)
			if (kind == Bond && nn.bond == name) || (kind == Bridge && nn.bridge == name) {
				f.Members = append(f.Members, m)
				if kind == Bond && nn.primary {
					f.BondPrimary = m
				}
			}
		}
	}
	if kind == VLAN {
		for _, p := range n.order {
			if slices.Contains(n.net(p).vlans, name) {
				f.VLANLink = p
			}
		}
		if f.VLANLink == "" {
			if l := n.link(name); l != nil {
				f.VLANLink = l.VLANLink
			}
		}
	}
	return f
}

func (n *ndState) ifaces() []Iface {
	out := []Iface{}
	for _, name := range n.order {
		out = append(out, n.have[name])
	}
	return out
}

// ownFile is the file in /etc that configures name alone, made when there
// is none: a copy of the one that configures it now (its [Match] reduced
// to the name when it was shared), or a new one.
func (n *ndState) ownFile(name string) (*ndFile, error) {
	cur := n.eff[name]
	if cur != nil && cur.etc && cur.owns(name) {
		return cur, nil
	}
	exists := func(base string) bool {
		return slices.ContainsFunc(n.files, func(f *ndFile) bool { return f.base == base })
	}
	var f *ndFile
	switch {
	case cur != nil && cur.owns(name): // read-only: overridden by a file of the same name
		f = cur.copyAs(ndEtc + cur.base)
	default:
		base := ""
		for _, pre := range []string{"10-", "05-", "01-", "00-"} {
			b := pre + name + ".network"
			if !exists(b) && (cur == nil || b < cur.base) {
				base = b
				break
			}
		}
		if base == "" {
			return nil, fmt.Errorf("%s: không đặt được tên file riêng đứng trước %s", name, cur.path)
		}
		if cur != nil {
			f = cur.copyAs(ndEtc + base)
			for _, s := range f.sections("Match") {
				f.dropSection(s)
			}
		} else {
			f = &ndFile{path: ndEtc + base, base: base, etc: true, isNew: true, dirty: true}
		}
		m := &ndSection{name: "Match", lines: []*ndLine{{key: "Name", val: name}}}
		f.secs = append([]*ndSection{m}, f.secs...)
	}
	n.files = append(n.files, f)
	n.nets = append(n.nets, f)
	slices.SortFunc(n.nets, func(a, b *ndFile) int { return strings.Compare(a.base, b.base) })
	n.eff[name] = f
	return f, nil
}

// writeNet changes what file says for one interface from cur to want.
func writeNet(file *ndFile, cur, want ndNet) {
	o, f := &cur.f, &want.f
	if f.DHCP4 != o.DHCP4 || f.DHCP6 != o.DHCP6 {
		v := ""
		switch {
		case f.DHCP4 && f.DHCP6:
			v = "yes"
		case f.DHCP4:
			v = "ipv4"
		case f.DHCP6:
			v = "ipv6"
		}
		file.setValue("Network", "DHCP", v)
	}
	if !sameStrings(f.Addrs, o.Addrs) {
		fresh := slices.Clone(f.Addrs)
		for _, s := range file.sections("Address") {
			a := secValue(s, "Address")
			if p, err := netip.ParsePrefix(a); err == nil {
				a = p.String()
			}
			switch {
			case a == "":
			case slices.Contains(f.Addrs, a): // its section, with its options, stays
				fresh = slices.DeleteFunc(fresh, func(x string) bool { return x == a })
			default:
				file.dropSection(s)
			}
		}
		file.setValues("Network", "Address", fresh)
	}
	if f.Gateway4 != o.Gateway4 || f.Gateway6 != o.Gateway6 || !sameRoutes(f.Routes, o.Routes) {
		for _, s := range file.sections("Route") {
			if _, _, ok := ndRoute(s); ok {
				file.dropSection(s)
			}
		}
		var gws []string
		for _, g := range []string{f.Gateway4, f.Gateway6} {
			if g != "" {
				gws = append(gws, g)
			}
		}
		file.setValues("Network", "Gateway", gws)
		for _, r := range f.Routes {
			s := file.addSection("Route")
			s.lines = []*ndLine{{key: "Destination", val: r.To}, {key: "Gateway", val: r.Via}}
			if r.Metric > 0 {
				s.lines = append(s.lines, &ndLine{key: "Metric", val: strconv.Itoa(r.Metric)})
			}
		}
	}
	if !sameStrings(f.DNS, o.DNS) {
		file.setValue("Network", "DNS", strings.Join(append(slices.Clone(f.DNS), cur.extraDNS...), " "))
	}
	if !sameStrings(f.Search, o.Search) {
		file.setValue("Network", "Domains", strings.Join(append(slices.Clone(f.Search), cur.extraDomains...), " "))
	}
	if f.MTU != o.MTU {
		file.setValue("Link", "MTUBytes", optItoa(f.MTU))
	}
	if f.Down != o.Down {
		file.setValue("Link", "ActivationPolicy", map[bool]string{true: "down"}[f.Down])
	}
	if want.bond != cur.bond {
		file.setValue("Network", "Bond", want.bond)
	}
	if want.bridge != cur.bridge {
		file.setValue("Network", "Bridge", want.bridge)
	}
	if want.primary != cur.primary {
		file.setValue("Network", "PrimarySlave", map[bool]string{true: "yes"}[want.primary])
	}
	if !sameStrings(want.vlans, cur.vlans) {
		file.setValues("Network", "VLAN", want.vlans)
	}
	file.tidy()
}

func optItoa(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

func sameNet(a, b ndNet) bool {
	return sameIP(&a.f, &b.f) && a.f.MTU == b.f.MTU && a.f.Down == b.f.Down && a.bond == b.bond && a.bridge == b.bridge &&
		a.primary == b.primary && sameStrings(a.vlans, b.vlans)
}

// writeDev writes the device settings of f into a .netdev, from old.
func writeDev(file *ndFile, old *Iface, f Iface) {
	set := func(sec, key, v string, changed bool) {
		if changed {
			file.setValue(sec, key, v)
		}
	}
	switch f.Kind {
	case Bond:
		set("Bond", "Mode", f.BondMode, f.BondMode != old.BondMode || file.value("Bond", "Mode") == "")
		set("Bond", "MIIMonitorSec", ndSpan(f.BondMiimon), f.BondMiimon != old.BondMiimon)
		set("Bond", "LACPTransmitRate", f.BondLACP, f.BondLACP != old.BondLACP)
		set("Bond", "TransmitHashPolicy", f.BondHash, f.BondHash != old.BondHash)
		set("Bond", "UpDelaySec", ndSpan(f.BondUpDelay), f.BondUpDelay != old.BondUpDelay)
		set("Bond", "DownDelaySec", ndSpan(f.BondDownDelay), f.BondDownDelay != old.BondDownDelay)
		set("Bond", "MinLinks", optItoa(f.BondMinLinks), f.BondMinLinks != old.BondMinLinks)
		set("Bond", "FailOverMACPolicy", f.BondFailMAC, f.BondFailMAC != old.BondFailMAC)
		for _, s := range file.sections("Bond") { // what the mode does not use goes, the tool's or not
			for _, l := range s.lines {
				if opt, ok := ndBondKernel[l.key]; ok && !bondFits(opt, f.BondMode) {
					file.setValues("Bond", l.key, nil)
				}
			}
		}
	case VLAN:
		set("VLAN", "Id", strconv.Itoa(f.VLANID), f.VLANID != old.VLANID || file.value("VLAN", "Id") == "")
	case Bridge:
		set("Bridge", "STP", map[bool]string{true: "yes", false: "no"}[f.STP], f.STP != old.STP || file.value("Bridge", "STP") == "")
	}
	if f.MTU != old.MTU && file.value("NetDev", "MTUBytes") != "" {
		file.setValue("NetDev", "MTUBytes", optItoa(f.MTU))
	}
	file.tidy()
}

func (n *ndState) plan(have, want []Iface) (*Plan, error) {
	p := &Plan{}
	for _, f := range want {
		// A VLAN is made by its link's .network; adding one for a link
		// networkd does not manage would take away its addresses.
		if f.Kind == VLAN && find(want, f.VLANLink) == nil {
			return nil, fmt.Errorf("%s: card gốc %s chưa được systemd-networkd quản lý; cấu hình %s trước", f.Name, f.VLANLink, f.VLANLink)
		}
		if old := find(have, f.Name); old != nil && old.Kind != f.Kind {
			return nil, fmt.Errorf("%s: không đổi loại card được", f.Name)
		}
		if old := find(have, f.Name); f.Down && (old == nil || !old.Down) && n.ver > 0 && n.ver < ndActivation {
			return nil, fmt.Errorf("%s: systemd %d trên server chưa có ActivationPolicy (cần %d trở lên) nên không giữ card tắt được", f.Name, n.ver, ndActivation)
		}
	}
	// Who belongs where, as wanted.
	master, primary, vlans := map[string]Iface{}, map[string]bool{}, map[string][]string{}
	for _, f := range want {
		for _, m := range f.Members {
			master[m] = f
		}
		if f.Kind == Bond && f.BondPrimary != "" {
			primary[f.BondPrimary] = true
		}
		if f.Kind == VLAN {
			vlans[f.VLANLink] = append(vlans[f.VLANLink], f.Name)
		}
	}
	var names []string
	addName := func(s string) {
		if s != "" && !slices.Contains(names, s) {
			names = append(names, s)
		}
	}
	for _, f := range want {
		addName(f.Name)
		for _, m := range f.Members {
			addName(m)
		}
	}
	for _, h := range have {
		addName(h.Name)
		for _, m := range h.Members {
			addName(m)
		}
		addName(h.VLANLink)
	}
	gone := map[string]bool{}
	for _, h := range have {
		if find(want, h.Name) == nil {
			gone[h.Name] = true
		}
	}
	// remade are the bonds and VLANs made anew for their device settings.
	remade := map[string]bool{}
	var pre, reconf, after []string
	for _, f := range want {
		old := find(have, f.Name)
		if old == nil || (f.Kind != Bond && f.Kind != VLAN) || sameDevice(old, &f) || !n.isLink(f.Name) {
			continue
		}
		remade[f.Name] = true
		pre = append(pre, "ip link delete "+Quote(f.Name)+" 2>/dev/null || true")
	}
	touch := func(name string) {
		if n.isLink(name) && !remade[name] && !gone[name] && !slices.Contains(reconf, name) {
			reconf = append(reconf, name)
		}
	}
	for _, name := range names {
		if gone[name] {
			continue
		}
		cur := n.net(name)
		var w ndNet
		switch f, h := find(want, name), find(have, name); {
		case f != nil:
			w.f = *f
		case h != nil:
			w.f = *h
		}
		w.f.Kept = nil
		w.extraDNS, w.extraDomains = cur.extraDNS, cur.extraDomains
		if m, ok := master[name]; ok {
			if m.Kind == Bond {
				w.bond = m.Name
			} else {
				w.bridge = m.Name
			}
		}
		w.primary = primary[name]
		w.vlans = vlans[name]
		if sameNet(cur, w) {
			continue
		}
		file, err := n.ownFile(name)
		if err != nil {
			return nil, err
		}
		writeNet(file, cur, w)
		touch(name)
		old := find(have, name)
		if old != nil && w.f.Down != old.Down {
			after = append(after, "ip link set dev "+Quote(name)+map[bool]string{true: " down", false: " up"}[w.f.Down]+" 2>/dev/null || true")
		} else if old == nil && w.f.Down {
			after = append(after, "ip link set dev "+Quote(name)+" down 2>/dev/null || true")
		}
		// Leaving a bond or bridge: networkd does not let go.
		if cur.bond != "" && cur.bond != w.bond && !remade[cur.bond] {
			pre = append(pre, "ip link set dev "+Quote(name)+" nomaster 2>/dev/null || true")
		} else if cur.bridge != "" && cur.bridge != w.bridge {
			pre = append(pre, "ip link set dev "+Quote(name)+" nomaster 2>/dev/null || true")
		}
	}
	for _, f := range want {
		if !f.Kind.IsVirtual() {
			continue
		}
		old := find(have, f.Name)
		dev := n.devs[f.Name]
		switch {
		case dev == nil || old == nil:
			base := "10-" + f.Name + ".netdev"
			for k := 2; slices.ContainsFunc(n.files, func(x *ndFile) bool { return x.base == base }); k++ {
				base = fmt.Sprintf("10-%s-%d.netdev", f.Name, k)
			}
			file := &ndFile{path: ndEtc + base, base: base, etc: true, isNew: true, dirty: true}
			kind := map[Kind]string{Bond: "bond", VLAN: "vlan", Bridge: "bridge"}[f.Kind]
			file.secs = []*ndSection{{name: "NetDev", lines: []*ndLine{{key: "Name", val: f.Name}, {key: "Kind", val: kind}}}}
			empty := Iface{Name: f.Name, Kind: f.Kind}
			writeDev(file, &empty, f)
			n.files = append(n.files, file)
		case !sameDevice(old, &f) || (f.MTU != old.MTU && dev.value("NetDev", "MTUBytes") != ""):
			if !dev.etc {
				c := dev.copyAs(ndEtc + dev.base)
				n.files = append(n.files, c)
				dev = c
			}
			writeDev(dev, old, f)
			if f.Kind == Bridge && f.STP != old.STP {
				after = append(after, fmt.Sprintf("ip link set dev %s type bridge stp_state %d", Quote(f.Name), boolInt(f.STP)))
			}
		}
		if remade[f.Name] {
			// A VLAN comes back with its link, a bond's ports join again.
			if f.Kind == VLAN {
				touch(f.VLANLink)
			}
			for _, m := range f.Members {
				touch(m)
			}
		}
	}
	for _, h := range have {
		if !gone[h.Name] {
			continue
		}
		if dev := n.devs[h.Name]; dev != nil {
			if !dev.etc {
				return nil, fmt.Errorf("%s được tạo bởi %s (ngoài /etc, chỉ đọc): không xoá được ở đây", h.Name, dev.path)
			}
			dev.gone = true
		}
		if f := n.eff[h.Name]; f != nil && f.etc && f.owns(h.Name) {
			f.gone = true
		}
		after = append(after, "ip link delete "+Quote(h.Name)+" 2>/dev/null || true")
	}
	for _, f := range n.files {
		switch {
		case f.gone && !f.isNew:
			p.Writes = append(p.Writes, Write{Path: f.path, Old: f.old, Delete: true})
		case f.gone || !f.dirty:
		case f.isNew:
			p.Writes = append(p.Writes, Write{Path: f.path, Data: []byte(f.render()), Mode: "644"})
		default:
			if data := f.render(); data != string(f.old) {
				p.Writes = append(p.Writes, Write{Path: f.path, Data: []byte(data), Old: f.old})
			}
		}
	}
	if len(p.Writes) == 0 {
		return p, nil
	}
	p.Pre = pre
	p.Verify = []string{"networkctl reload"}
	p.Undo = []string{"networkctl reload 2>/dev/null || true"}
	if len(remade) > 0 {
		// After its device is deleted, networkd 255 makes a bond anew on
		// a second reload only, and its ports then hang "configuring":
		// a restart makes everything as the files say.
		p.Post = append(p.Post, "systemctl restart systemd-networkd")
	} else if len(reconf) > 0 {
		var q []string
		for _, r := range reconf {
			q = append(q, Quote(r))
		}
		p.Post = append(p.Post, "networkctl reconfigure "+strings.Join(q, " "))
	}
	p.Post = append(p.Post, after...)
	return p, nil
}
