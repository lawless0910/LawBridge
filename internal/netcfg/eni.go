package netcfg

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ifupdown keeps its configuration in /etc/network/interfaces and the
// files it sources from /etc/network/interfaces.d. Stanzas the tool does
// not change are written back line for line; changed ones keep the
// options the tool does not know. ifupdown2 (Proxmox) applies with
// ifreload; plain ifupdown takes the changed interfaces down with the
// old files and up with the new ones.

const eniMain = "/etc/network/interfaces"

var eniKeywords = []string{"iface", "mapping", "auto", "source", "source-directory", "source-dir", "template", "rename"}

// Options the tool edits; others in a stanza stay as they are.
var eniManaged = []string{"address", "netmask", "gateway", "dns-nameservers", "dns-search", "mtu",
	"bond-slaves", "bond-mode", "bond-miimon", "bond-lacp-rate", "bond-xmit-hash-policy", "bond-primary",
	"bond-updelay", "bond-downdelay", "bond-min-links", "bond-fail-over-mac",
	"vlan-raw-device", "vlan-id", "bridge-ports", "bridge-stp"}

var eniRouteRE = regexp.MustCompile(`^(?:post-)?up\s+ip\s+(?:-6\s+)?route\s+add\s+(\S+)\s+via\s+(\S+)(?:\s+metric\s+(\d+))?\s*$`)
var eniRouteDelRE = regexp.MustCompile(`^(?:pre-)?down\s+ip\s+(?:-6\s+)?route\s+del\s+`)
var vlanNameRE = regexp.MustCompile(`^(?:(.+)\.(\d+)|vlan(\d+))$`)

var bondModeNum = map[string]string{"0": "balance-rr", "1": "active-backup", "2": "balance-xor", "3": "broadcast", "4": "802.3ad", "5": "balance-tlb", "6": "balance-alb"}

type eniOpt struct {
	key, val string // key "" for a comment line
	raw      string
}

type eniStanza struct {
	name, family, method string
	opts                 []eniOpt
	raw                  []string
	changed              bool
}

type eniBlock struct {
	raw     []string
	stanza  *eniStanza
	autoKW  string // "auto", "allow-hotplug", ...
	names   []string
	changed bool
	gone    bool
}

type eniFile struct {
	path   string
	blocks []*eniBlock
	old    []byte
	indent string
	dirty  bool
}

type eniState struct {
	files []*eniFile
	order []string
	v2    bool // ifupdown2: ifreload, several addresses per stanza
	query bool // ifquery is there to check the files (not in BusyBox)
	notes []string
	have  map[string]Iface
}

func readENI(files map[string]File) (*eniState, error) {
	e := &eniState{have: map[string]Iface{}}
	paths := []string{eniMain}
	for p := range files {
		if strings.HasPrefix(p, "/etc/network/interfaces.d/") {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths[1:])
	for _, p := range paths {
		f, ok := files[p]
		if !ok {
			continue
		}
		e.files = append(e.files, parseENIFile(p, f.Data))
	}
	for _, s := range e.stanzas() {
		if s.name != "lo" && !slices.Contains(e.order, s.name) {
			e.order = append(e.order, s.name)
		}
	}
	for _, n := range e.order {
		e.have[n] = e.parse(n)
	}
	// Without "auto" or "allow-", nothing brings an interface up at boot;
	// bond and bridge members come up with what they belong to.
	members := map[string]bool{}
	for _, f := range e.have {
		for _, m := range f.Members {
			members[m] = true
		}
	}
	for _, n := range e.order {
		if f := e.have[n]; !members[n] && !e.hasAuto(n) {
			f.Down = true
			e.have[n] = f
		}
	}
	return e, nil
}

func parseENIFile(path string, data []byte) *eniFile {
	f := &eniFile{path: path, old: data, indent: "    "}
	var cur *eniBlock
	closeStanza := func() {
		if cur == nil {
			return
		}
		// Blank lines and comments at column 0 after the options belong
		// to what follows, not to the stanza.
		s := cur.stanza
		k := len(s.opts)
		for k > 0 && (s.opts[k-1].key == "" && (strings.TrimSpace(s.opts[k-1].raw) == "" || !startsSpace(s.opts[k-1].raw))) {
			k--
		}
		var tail []string
		for _, o := range s.opts[k:] {
			tail = append(tail, o.raw)
		}
		s.opts = s.opts[:k]
		s.raw = s.raw[:len(s.raw)-len(tail)]
		cur = nil
		if len(tail) > 0 {
			f.blocks = append(f.blocks, &eniBlock{raw: tail})
		}
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(data) == 0 {
		lines = nil
	}
	seenIndent := false
	for i := 0; i < len(lines); i++ {
		raw := []string{lines[i]}
		logical := lines[i]
		for strings.HasSuffix(logical, `\`) && i+1 < len(lines) {
			i++
			raw = append(raw, lines[i])
			logical = strings.TrimSuffix(logical, `\`) + " " + strings.TrimSpace(lines[i])
		}
		t := strings.TrimSpace(logical)
		fields := strings.Fields(t)
		kw := ""
		if len(fields) > 0 {
			kw = fields[0]
		}
		isKW := slices.Contains(eniKeywords, kw) || strings.HasPrefix(kw, "allow-")
		switch {
		case isKW && kw == "iface" && len(fields) >= 4:
			closeStanza()
			cur = &eniBlock{stanza: &eniStanza{name: fields[1], family: fields[2], method: fields[3], raw: raw}}
			f.blocks = append(f.blocks, cur)
		case isKW && (kw == "auto" || strings.HasPrefix(kw, "allow-")):
			closeStanza()
			f.blocks = append(f.blocks, &eniBlock{raw: raw, autoKW: kw, names: fields[1:]})
		case isKW:
			closeStanza()
			f.blocks = append(f.blocks, &eniBlock{raw: raw})
		case cur != nil:
			o := eniOpt{raw: strings.Join(raw, "\n")}
			if t != "" && !strings.HasPrefix(t, "#") {
				k, v, _ := strings.Cut(t, " ")
				o.key, o.val = strings.ReplaceAll(k, "_", "-"), strings.TrimSpace(v)
				if !seenIndent && startsSpace(lines[i]) {
					f.indent = lines[i][:len(lines[i])-len(strings.TrimLeft(lines[i], " \t"))]
					seenIndent = true
				}
			}
			cur.stanza.opts = append(cur.stanza.opts, o)
			cur.stanza.raw = append(cur.stanza.raw, raw...)
		default:
			f.blocks = append(f.blocks, &eniBlock{raw: raw})
		}
	}
	closeStanza()
	return f
}

func startsSpace(s string) bool { return s != "" && (s[0] == ' ' || s[0] == '\t') }

func (e *eniState) stanzas() []*eniStanza {
	var out []*eniStanza
	for _, f := range e.files {
		for _, b := range f.blocks {
			if b.stanza != nil && !b.gone {
				out = append(out, b.stanza)
			}
		}
	}
	return out
}

func (e *eniState) stanzasOf(name string) []*eniStanza {
	var out []*eniStanza
	for _, s := range e.stanzas() {
		if s.name == name {
			out = append(out, s)
		}
	}
	return out
}

func (e *eniState) ifaces() []Iface {
	out := []Iface{}
	for _, n := range e.order {
		out = append(out, e.have[n])
	}
	return out
}

func (s *eniStanza) opt(key string) (string, bool) {
	for _, o := range s.opts {
		if o.key == key {
			return o.val, true
		}
	}
	return "", false
}

func (s *eniStanza) all(key string) []string {
	var out []string
	for _, o := range s.opts {
		if o.key == key {
			out = append(out, o.val)
		}
	}
	return out
}

func (e *eniState) parse(name string) Iface {
	f := Iface{Name: name, Kind: Ethernet}
	sts := e.stanzasOf(name)
	get := func(key string) string {
		for _, s := range sts {
			if v, ok := s.opt(key); ok {
				return v
			}
		}
		return ""
	}
	kept := 0
	for _, s := range sts {
		v6 := s.family == "inet6"
		switch s.method {
		case "dhcp":
			if v6 {
				f.DHCP6 = true
			} else {
				f.DHCP4 = true
			}
		case "auto":
			if v6 {
				f.DHCP6 = true
			}
		case "static":
			mask, _ := s.opt("netmask")
			for _, a := range s.all("address") {
				f.Addrs = append(f.Addrs, eniPrefix(a, mask, v6))
			}
			if g, ok := s.opt("gateway"); ok {
				if v6 {
					f.Gateway6 = g
				} else {
					f.Gateway4 = g
				}
			}
		}
		for _, o := range s.opts {
			line := o.key + " " + o.val
			if m := eniRouteRE.FindStringSubmatch(line); m != nil {
				r := Route{To: m[1], Via: m[2]}
				r.Metric, _ = strconv.Atoi(m[3])
				f.Routes = append(f.Routes, r)
			} else if (o.key == "up" || o.key == "post-up") && strings.Contains(o.val, "route") {
				kept++
			}
		}
	}
	f.DNS = strings.Fields(get("dns-nameservers"))
	f.Search = strings.Fields(get("dns-search"))
	f.MTU, _ = strconv.Atoi(get("mtu"))
	members := func(v string) []string {
		if v == "none" {
			return nil
		}
		return strings.Fields(v)
	}
	switch {
	case get("bond-slaves") != "" || get("bond-mode") != "":
		f.Kind = Bond
		f.Members = members(get("bond-slaves"))
		if len(f.Members) == 0 {
			for _, s := range e.stanzas() {
				if v, _ := s.opt("bond-master"); v == name && !slices.Contains(f.Members, s.name) {
					f.Members = append(f.Members, s.name)
				}
			}
		}
		f.BondMode = get("bond-mode")
		if m, ok := bondModeNum[f.BondMode]; ok {
			f.BondMode = m
		}
		if f.BondMode == "" {
			f.BondMode = "balance-rr"
		}
		f.BondMiimon, _ = strconv.Atoi(get("bond-miimon"))
		switch get("bond-lacp-rate") {
		case "1", "fast":
			f.BondLACP = "fast"
		case "0", "slow":
			f.BondLACP = "slow"
		}
		f.BondHash = get("bond-xmit-hash-policy")
		f.BondPrimary = get("bond-primary")
		f.BondUpDelay, _ = strconv.Atoi(get("bond-updelay"))
		f.BondDownDelay, _ = strconv.Atoi(get("bond-downdelay"))
		f.BondMinLinks, _ = strconv.Atoi(get("bond-min-links"))
		f.BondFailMAC = failMAC(get("bond-fail-over-mac"))
	case get("bridge-ports") != "":
		f.Kind = Bridge
		f.Members = members(get("bridge-ports"))
		switch get("bridge-stp") {
		case "on", "yes", "1":
			f.STP = true
		}
	case get("vlan-raw-device") != "" || get("vlan-id") != "" || vlanNameRE.MatchString(name):
		f.Kind = VLAN
		f.VLANLink = get("vlan-raw-device")
		f.VLANID, _ = strconv.Atoi(get("vlan-id"))
		if m := vlanNameRE.FindStringSubmatch(name); m != nil {
			if f.VLANLink == "" {
				f.VLANLink = m[1]
			}
			if f.VLANID == 0 {
				f.VLANID, _ = strconv.Atoi(m[2] + m[3])
			}
		}
	}
	if kept > 0 {
		f.Kept = append(f.Kept, fmt.Sprintf("%d lệnh route khác", kept))
	}
	seen := map[string]bool{}
	for _, s := range sts {
		for _, o := range s.opts {
			if o.key != "" && !slices.Contains(eniManaged, o.key) && !eniRouteRE.MatchString(o.key+" "+o.val) &&
				!eniRouteDelRE.MatchString(o.key+" "+o.val) && !seen[o.key] && !(o.key == "up" || o.key == "post-up") {
				seen[o.key] = true
				f.Kept = append(f.Kept, o.key)
			}
		}
	}
	return f
}

// eniPrefix turns "address 10.0.0.5" + "netmask 255.255.255.0" into
// "10.0.0.5/24".
func eniPrefix(addr, mask string, v6 bool) string {
	if strings.Contains(addr, "/") {
		if p, err := netip.ParsePrefix(addr); err == nil {
			return p.String()
		}
		return addr
	}
	bits := -1
	if n, err := strconv.Atoi(mask); err == nil {
		bits = n
	} else if m, err := netip.ParseAddr(mask); err == nil && m.Is4() {
		b := m.As4()
		bits = 0
		for _, x := range b {
			for x&0x80 != 0 {
				bits++
				x <<= 1
			}
		}
	}
	if bits < 0 {
		if v6 {
			bits = 64
		} else {
			bits = 24
		}
	}
	return fmt.Sprintf("%s/%d", addr, bits)
}

func (e *eniState) plan(have, want []Iface) (*Plan, error) {
	p := &Plan{}
	var down, up []string // classic ifupdown
	members := map[string]bool{}
	for _, f := range want {
		for _, m := range f.Members {
			members[m] = true
		}
	}
	for _, f := range want {
		if !e.v2 {
			v4, v6 := splitFamilies(f.Addrs)
			if len(v4) > 1 || len(v6) > 1 {
				return nil, fmt.Errorf("%s: ifupdown (bản thường) chỉ nhận một địa chỉ cho mỗi loại IPv4/IPv6", f.Name)
			}
			if f.Kind == VLAN && f.Name != fmt.Sprintf("%s.%d", f.VLANLink, f.VLANID) && f.Name != fmt.Sprintf("vlan%d", f.VLANID) {
				return nil, fmt.Errorf("%s: với ifupdown, VLAN phải đặt tên %s.%d hoặc vlan%d", f.Name, f.VLANLink, f.VLANID, f.VLANID)
			}
		}
		old := find(have, f.Name)
		if old != nil && old.Kind != f.Kind {
			return nil, fmt.Errorf("%s: không đổi loại card được", f.Name)
		}
		if old != nil && sameConfig(old, &f) {
			continue
		}
		e.write(f, members[f.Name])
		if old != nil {
			down = append(down, f.Name)
		}
		up = append(up, f.Name)
		for _, m := range f.Members {
			if len(e.stanzasOf(m)) == 0 {
				e.write(Iface{Name: m, Kind: Ethernet}, true)
			}
		}
	}
	var gone []string
	for _, h := range have {
		if find(want, h.Name) == nil {
			e.remove(h.Name)
			down = append(down, h.Name)
			gone = append(gone, h.Name)
		}
	}
	for _, f := range e.files {
		if !f.dirty {
			continue
		}
		w := Write{Path: f.path, Data: []byte(f.render())}
		if f.old != nil {
			w.Old = f.old
		} else {
			w.Mode = "644"
		}
		p.Writes = append(p.Writes, w)
	}
	if len(p.Writes) == 0 {
		return p, nil
	}
	p.Verify = []string{"ifquery -a >/dev/null"}
	if !e.query {
		p.Verify = []string{"ifup -n -a >/dev/null"}
	}
	// shut is what goes down and stays down: ifreload and ifup leave alone
	// what is not "auto", but do not take it down either.
	var shut []string
	for _, f := range want {
		if old := find(have, f.Name); f.Down && (old == nil || !old.Down || !sameConfig(old, &f)) {
			shut = append(shut, "ifdown "+Quote(f.Name)+" 2>/dev/null || true", "ip link set dev "+Quote(f.Name)+" down 2>/dev/null || true")
		}
	}
	if e.v2 {
		// A bond or VLAN whose own settings change is made anew: not every
		// one of them can change on a device that exists. Bridges change
		// in place, so the VMs' ports on them stay.
		for _, f := range want {
			if old := find(have, f.Name); old != nil && (f.Kind == Bond || f.Kind == VLAN) && !sameDevice(old, &f) {
				p.Post = append(p.Post, "ip link delete "+Quote(f.Name)+" 2>/dev/null || true")
			}
		}
		p.Post = append(p.Post, "ifreload -a")
		for _, g := range gone {
			p.Post = append(p.Post, "ip link delete "+Quote(g)+" 2>/dev/null || true")
		}
		p.Post = append(p.Post, shut...)
		return p, nil
	}
	rank := func(n string) int {
		f := find(want, n)
		if f == nil {
			f = find(have, n)
		}
		switch f.Kind {
		case VLAN:
			return 0
		case Bridge:
			return 1
		case Bond:
			return 2
		}
		return 3
	}
	slices.SortStableFunc(down, func(a, b string) int { return rank(a) - rank(b) })
	slices.SortStableFunc(up, func(a, b string) int { return rank(b) - rank(a) })
	for _, n := range down {
		p.Pre = append(p.Pre, "ifdown "+Quote(n)+" 2>/dev/null || true")
		p.Undo = append(p.Undo, "ifup "+Quote(n)+" 2>/dev/null || true")
	}
	for _, g := range gone {
		p.Post = append(p.Post, "ip link delete "+Quote(g)+" 2>/dev/null || true")
	}
	for _, n := range up {
		if f := find(want, n); !members[n] && !f.Down {
			p.Post = append(p.Post, "ifup "+Quote(n))
		}
	}
	p.Post = append(p.Post, shut...)
	return p, nil
}

// write replaces the stanzas of f.Name with f, or adds them.
func (e *eniState) write(f Iface, member bool) {
	old := e.stanzasOf(f.Name)
	var inet4, inet6 *eniStanza
	for _, s := range old {
		if s.family == "inet" && inet4 == nil {
			inet4 = s
		} else if s.family == "inet6" && inet6 == nil {
			inet6 = s
		}
	}
	// Options the tool does not edit stay, routes it does not know too.
	keep := func(s *eniStanza) []eniOpt {
		if s == nil {
			return nil
		}
		var out []eniOpt
		for _, o := range s.opts {
			line := o.key + " " + o.val
			if slices.Contains(eniManaged, o.key) || eniRouteRE.MatchString(line) || o.key == "bond-master" ||
				(eniRouteDelRE.MatchString(line) && e.managedDel(s, o.val)) {
				continue
			}
			// What the bond mode does not use goes, the tool's or not.
			if opt, ok := strings.CutPrefix(o.key, "bond-"); ok && f.Kind == Bond && !bondFits(strings.ReplaceAll(opt, "-", "_"), f.BondMode) {
				continue
			}
			out = append(out, o)
		}
		return out
	}
	v4, v6 := splitFamilies(f.Addrs)
	n4 := &eniStanza{name: f.Name, family: "inet", changed: true, opts: keep(inet4)}
	add := func(s *eniStanza, k, v string) { s.opts = append(s.opts, eniOpt{key: k, val: v}) }
	switch {
	case f.DHCP4:
		n4.method = "dhcp"
	case len(v4) > 0:
		n4.method = "static"
		for _, a := range v4 {
			e.addAddr(n4, a)
		}
		if f.Gateway4 != "" {
			add(n4, "gateway", f.Gateway4)
		}
	default:
		n4.method = "manual"
	}
	if f.MTU > 0 {
		add(n4, "mtu", strconv.Itoa(f.MTU))
	}
	if len(f.DNS) > 0 {
		add(n4, "dns-nameservers", strings.Join(f.DNS, " "))
	}
	if len(f.Search) > 0 {
		add(n4, "dns-search", strings.Join(f.Search, " "))
	}
	ports := func() string {
		if len(f.Members) == 0 {
			return "none"
		}
		return strings.Join(f.Members, " ")
	}
	switch f.Kind {
	case Bond:
		add(n4, "bond-slaves", ports())
		add(n4, "bond-mode", f.BondMode)
		if f.BondMiimon > 0 {
			add(n4, "bond-miimon", strconv.Itoa(f.BondMiimon))
		}
		if f.BondLACP != "" {
			add(n4, "bond-lacp-rate", f.BondLACP)
		}
		if f.BondHash != "" {
			add(n4, "bond-xmit-hash-policy", f.BondHash)
		}
		if f.BondPrimary != "" {
			add(n4, "bond-primary", f.BondPrimary)
		}
		if f.BondUpDelay > 0 {
			add(n4, "bond-updelay", strconv.Itoa(f.BondUpDelay))
		}
		if f.BondDownDelay > 0 {
			add(n4, "bond-downdelay", strconv.Itoa(f.BondDownDelay))
		}
		if f.BondMinLinks > 0 {
			add(n4, "bond-min-links", strconv.Itoa(f.BondMinLinks))
		}
		if f.BondFailMAC != "" {
			add(n4, "bond-fail-over-mac", f.BondFailMAC)
		}
	case Bridge:
		add(n4, "bridge-ports", ports())
		add(n4, "bridge-stp", map[bool]string{true: "on", false: "off"}[f.STP])
	case VLAN:
		add(n4, "vlan-raw-device", f.VLANLink)
		if e.v2 {
			add(n4, "vlan-id", strconv.Itoa(f.VLANID))
		}
	}
	for _, r := range f.Routes {
		if strings.Contains(r.To, ":") {
			continue
		}
		add(n4, "post-up", eniRouteCmd("add", r))
		add(n4, "pre-down", eniRouteCmd("del", r)+" || true")
	}
	var n6 *eniStanza
	if f.DHCP6 || len(v6) > 0 || inet6 != nil && len(keep(inet6)) > 0 {
		n6 = &eniStanza{name: f.Name, family: "inet6", changed: true, opts: keep(inet6)}
		switch {
		case len(v6) > 0:
			n6.method = "static"
			for _, a := range v6 {
				e.addAddr(n6, a)
			}
			if f.Gateway6 != "" {
				add(n6, "gateway", f.Gateway6)
			}
		case f.DHCP6 && inet6 != nil && inet6.method == "dhcp":
			n6.method = "dhcp"
		case f.DHCP6:
			n6.method = "auto"
		default:
			n6.method = "manual"
		}
		for _, r := range f.Routes {
			if strings.Contains(r.To, ":") {
				add(n6, "post-up", eniRouteCmd("add", r))
				add(n6, "pre-down", eniRouteCmd("del", r)+" || true")
			}
		}
	}
	// Shut down: nothing brings it up at boot.
	e.replace(f.Name, []*eniStanza{n4, n6}, !member && !f.Down)
	if f.Down {
		e.unauto(f.Name)
	}
}

func eniRouteCmd(op string, r Route) string {
	fam := ""
	if strings.Contains(r.To, ":") {
		fam = "-6 "
	}
	s := fmt.Sprintf("ip %sroute %s %s via %s", fam, op, r.To, r.Via)
	if r.Metric > 0 && op == "add" {
		s += fmt.Sprintf(" metric %d", r.Metric)
	}
	return s
}

// managedDel reports whether a "down ip route del" line undoes a route
// the tool manages in the same stanza.
func (e *eniState) managedDel(s *eniStanza, val string) bool {
	for _, o := range s.opts {
		if m := eniRouteRE.FindStringSubmatch(o.key + " " + o.val); m != nil && strings.Contains(val, " "+m[1]+" ") {
			return true
		}
	}
	return false
}

// replace puts new stanzas where the old ones were (nil ones dropped),
// or at the end of the main file, and makes sure "auto name" is there
// when auto is set.
func (e *eniState) replace(name string, sts []*eniStanza, auto bool) {
	placed := false
	var main *eniFile
	for _, f := range e.files {
		if f.path == eniMain {
			main = f
		}
	}
	for _, f := range e.files {
		var out []*eniBlock
		for _, b := range f.blocks {
			if b.stanza == nil || b.stanza.name != name || b.gone {
				out = append(out, b)
				continue
			}
			f.dirty = true
			if !placed {
				placed = true
				for _, s := range sts {
					if s != nil {
						out = append(out, &eniBlock{stanza: s, changed: true})
					}
				}
			}
		}
		f.blocks = out
	}
	if !placed {
		if main == nil {
			main = &eniFile{path: eniMain, indent: "    "}
			e.files = append([]*eniFile{main}, e.files...)
		}
		if len(main.blocks) > 0 {
			main.blocks = append(main.blocks, &eniBlock{raw: []string{""}})
		}
		if auto {
			main.blocks = append(main.blocks, &eniBlock{autoKW: "auto", names: []string{name}, changed: true})
		}
		for _, s := range sts {
			if s != nil {
				main.blocks = append(main.blocks, &eniBlock{stanza: s, changed: true})
			}
		}
		main.dirty = true
		return
	}
	if auto && !e.hasAuto(name) {
		for _, f := range e.files {
			for k, b := range f.blocks {
				if b.stanza != nil && b.stanza.name == name {
					f.blocks = slices.Insert(f.blocks, k, &eniBlock{autoKW: "auto", names: []string{name}, changed: true})
					return
				}
			}
		}
	}
}

func (e *eniState) hasAuto(name string) bool {
	for _, f := range e.files {
		for _, b := range f.blocks {
			if b.autoKW != "" && !b.gone && slices.Contains(b.names, name) {
				return true
			}
		}
	}
	return false
}

// remove drops every stanza of name and its auto/allow mentions.
func (e *eniState) remove(name string) {
	e.replace(name, nil, false)
	e.unauto(name)
}

// unauto drops name from the auto and allow- lines.
func (e *eniState) unauto(name string) {
	for _, f := range e.files {
		for _, b := range f.blocks {
			if b.autoKW == "" || !slices.Contains(b.names, name) {
				continue
			}
			b.names = slices.DeleteFunc(slices.Clone(b.names), func(n string) bool { return n == name })
			b.changed, f.dirty = true, true
			if len(b.names) == 0 {
				b.gone = true
			}
		}
	}
}

func (f *eniFile) render() string {
	var b strings.Builder
	for _, bl := range f.blocks {
		switch {
		case bl.gone:
		case bl.autoKW != "" && bl.changed:
			b.WriteString(bl.autoKW + " " + strings.Join(bl.names, " ") + "\n")
		case bl.stanza != nil && bl.changed:
			s := bl.stanza
			fmt.Fprintf(&b, "iface %s %s %s\n", s.name, s.family, s.method)
			for _, o := range s.opts {
				if o.key == "" || o.raw != "" {
					b.WriteString(o.raw + "\n")
				} else {
					b.WriteString(f.indent + o.key + " " + o.val + "\n")
				}
			}
		case bl.stanza != nil:
			for _, l := range bl.stanza.raw {
				b.WriteString(l + "\n")
			}
		default:
			for _, l := range bl.raw {
				b.WriteString(l + "\n")
			}
		}
	}
	return b.String()
}

// failMAC reads a fail_over_mac setting, a name or its number.
func failMAC(v string) string {
	switch v {
	case "0", "none":
		return "none"
	case "1", "active":
		return "active"
	case "2", "follow":
		return "follow"
	}
	return ""
}

// addAddr writes an address: "address a/p", or for BusyBox ifup, which
// wants a netmask, "address a" and "netmask m" (the prefix length for
// IPv6).
func (e *eniState) addAddr(s *eniStanza, a string) {
	p, err := netip.ParsePrefix(a)
	if e.query || err != nil {
		s.opts = append(s.opts, eniOpt{key: "address", val: a})
		return
	}
	mask := strconv.Itoa(p.Bits())
	if p.Addr().Is4() {
		m := net.CIDRMask(p.Bits(), 32)
		mask = net.IP(m).String()
	}
	s.opts = append(s.opts, eniOpt{key: "address", val: p.Addr().String()}, eniOpt{key: "netmask", val: mask})
}
