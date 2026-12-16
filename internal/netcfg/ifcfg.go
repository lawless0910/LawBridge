package netcfg

import (
	"fmt"
	"net/netip"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ifcfg files are shell variables, one file an interface:
//
//   - Red Hat network-scripts (RHEL/CentOS 6 and 7 without
//     NetworkManager): /etc/sysconfig/network-scripts/ifcfg-NAME, with
//     routes in route-NAME and route6-NAME ("ip route" arguments, or
//     ADDRESS0=/NETMASK0=/GATEWAY0=). Applied with ifdown and ifup.
//   - SUSE wicked: /etc/sysconfig/network/ifcfg-NAME, with routes in
//     ifroute-NAME and the shared routes file ("dest gateway mask
//     interface [options]"). DNS is for the whole machine there, in
//     /etc/sysconfig/network/config. Applied with wicked ifreload.
//
// The two name the same things differently (RHEL / SUSE): BOOTPROTO
// none|dhcp / static|dhcp|dhcp4|dhcp6, IPADDR+PREFIX, IPADDR1.. /
// IPADDR='a/p', IPADDR_x, MASTER+SLAVE=yes on the port / BONDING_SLAVE_n
// on the bond, BONDING_OPTS / BONDING_MODULE_OPTS, VLAN=yes+PHYSDEV /
// ETHERDEVICE+VLAN_ID, TYPE=Bridge+BRIDGE= on the port / BRIDGE=yes+
// BRIDGE_PORTS, ONBOOT=no / STARTMODE=manual for a card kept shut down.
// Lines the tool does not change stay as they are, comments too.

const (
	icRHELDir    = "/etc/sysconfig/network-scripts/"
	icSUSEDir    = "/etc/sysconfig/network/"
	icSUSERoutes = icSUSEDir + "routes"
	icSUSEConfig = icSUSEDir + "config"
)

var icKeyRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)=(.*)$`)

type icLine struct {
	raw      string
	key, val string // key "" for comments, blank lines and anything else
}

type icFile struct {
	path               string
	lines              []*icLine
	old                []byte
	isNew, dirty, gone bool
	suse               bool
}

func parseIC(p string, data []byte, suse bool) *icFile {
	f := &icFile{path: p, old: data, suse: suse}
	for _, l := range splitLines(string(data)) {
		l = strings.TrimRight(l, "\r")
		ln := &icLine{raw: l}
		t := strings.TrimPrefix(strings.TrimSpace(l), "export ")
		if m := icKeyRE.FindStringSubmatch(t); m != nil {
			ln.key, ln.val = m[1], icUnquote(m[2])
		}
		f.lines = append(f.lines, ln)
	}
	return f
}

// icUnquote reads a shell word: 'single', "double" with backslashes, or
// bare; what follows a blank is a comment.
func icUnquote(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				return b.String() + s[i+1:]
			}
			b.WriteString(s[i+1 : i+1+j])
			i += j + 1
		case c == '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
				if s[i] == '\\' && i+1 < len(s) && strings.IndexByte("\"\\$`", s[i+1]) >= 0 {
					i++
				}
				b.WriteByte(s[i])
			}
		case c == '\\' && i+1 < len(s):
			i++
			b.WriteByte(s[i])
		case c == ' ' || c == '\t' || c == ';':
			return b.String()
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func (f *icFile) get(key string) string {
	v := ""
	for _, l := range f.lines {
		if l.key == key {
			v = l.val
		}
	}
	return v
}

// keys lists the keys set to something, in file order, once each.
func (f *icFile) keys() []string {
	var out []string
	for _, l := range f.lines {
		if l.key != "" && !slices.Contains(out, l.key) {
			out = append(out, l.key)
		}
	}
	return out
}

// set gives key a value where it is, or at the end; "" deletes it.
func (f *icFile) set(key, val string) {
	if f.get(key) == val && (val != "" || !slices.ContainsFunc(f.lines, func(l *icLine) bool { return l.key == key })) {
		return
	}
	f.dirty = true
	last := -1
	for i, l := range f.lines {
		if l.key == key {
			last = i
		}
	}
	var out []*icLine
	for i, l := range f.lines {
		switch {
		case l.key != key:
			out = append(out, l)
		case i == last && val != "":
			out = append(out, &icLine{key: key, val: val})
		}
	}
	if last < 0 && val != "" {
		out = append(out, &icLine{key: key, val: val})
	}
	f.lines = out
}

func (f *icFile) render() string {
	var b strings.Builder
	for _, l := range f.lines {
		if l.raw != "" || l.key == "" {
			b.WriteString(l.raw + "\n")
			continue
		}
		b.WriteString(l.key + "=" + icQuote(l.val, f.suse) + "\n")
	}
	return b.String()
}

// icQuote writes a value as each system writes its own: SUSE in single
// quotes, Red Hat bare when it can.
func icQuote(v string, suse bool) string {
	if suse {
		return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
	}
	if v != "" && strings.Trim(v, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:,+@=%-") == "" {
		return v
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`, "`", "\\`").Replace(v) + `"`
}

// icBackup reports whether the scripts skip a file for its name.
func icBackup(base string) bool {
	for _, s := range []string{"~", ".bak", ".orig", ".rpmnew", ".rpmorig", ".rpmsave", ".old", ".swp"} {
		if strings.HasSuffix(base, s) {
			return true
		}
	}
	return strings.Contains(base, ":") // aliases, ifcfg-eth0:1
}

type icState struct {
	suse   bool
	dir    string
	files  map[string]*icFile // every file read or made, by path
	byName map[string]*icFile // interface: its ifcfg file
	order  []string
	have   map[string]Iface
	notes  []string
	links  []Link
}

func readIfcfg(files map[string]File, links []Link, suse bool) *icState {
	s := &icState{suse: suse, dir: icRHELDir, files: map[string]*icFile{}, byName: map[string]*icFile{}, have: map[string]Iface{}, links: links}
	if suse {
		s.dir = icSUSEDir
	}
	var paths []string
	for p := range files {
		if strings.HasPrefix(p, s.dir) && !strings.Contains(p[len(s.dir):], "/") {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	for _, p := range paths {
		base := path.Base(p)
		f := parseIC(p, files[p].Data, suse)
		s.files[p] = f
		if !strings.HasPrefix(base, "ifcfg-") || base == "ifcfg-lo" {
			continue
		}
		if icBackup(base) {
			if strings.Contains(base, ":") {
				s.notes = append(s.notes, fmt.Sprintf("%s là địa chỉ phụ kiểu cũ (alias): công cụ không sửa, giữ nguyên.", p))
			}
			continue
		}
		name := strings.TrimPrefix(base, "ifcfg-")
		if d := f.get("DEVICE"); d != "" && !suse {
			name = d
		}
		if s.byName[name] != nil {
			continue
		}
		kind := s.kindOf(f, name)
		if kind == "" {
			s.notes = append(s.notes, fmt.Sprintf("%s: loại card %q công cụ không sửa, giữ nguyên.", p, f.get("TYPE")))
			continue
		}
		s.byName[name] = f
		s.order = append(s.order, name)
		s.have[name] = Iface{Name: name, Kind: kind}
	}
	for _, n := range s.order {
		s.have[n] = s.parse(n)
	}
	if suse {
		if c, ok := files[icSUSEConfig]; ok {
			cf := parseIC(icSUSEConfig, c.Data, true)
			if d, sr := cf.get("NETCONFIG_DNS_STATIC_SERVERS"), cf.get("NETCONFIG_DNS_STATIC_SEARCHLIST"); d != "" || sr != "" {
				s.notes = append(s.notes, fmt.Sprintf("DNS đặt chung cho cả máy trong %s: máy chủ %q, search %q (công cụ không sửa phần này).", icSUSEConfig, d, sr))
			}
		}
	} else if g, ok := files["/etc/sysconfig/network"]; ok {
		if gw := parseIC("/etc/sysconfig/network", g.Data, false).get("GATEWAY"); gw != "" {
			s.notes = append(s.notes, fmt.Sprintf("/etc/sysconfig/network đặt gateway chung %s: công cụ không sửa file này; gateway của card (GATEWAY trong ifcfg) được ưu tiên.", gw))
		}
	}
	return s
}

func (s *icState) kindOf(f *icFile, name string) Kind {
	if s.suse {
		switch {
		case ndBool(f.get("BONDING_MASTER")):
			return Bond
		case ndBool(f.get("BRIDGE")):
			return Bridge
		case f.get("ETHERDEVICE") != "" || ndBool(f.get("VLAN")):
			return VLAN
		case f.get("TUNNEL") != "" || f.get("WIRELESS_MODE") != "" || f.get("WIRELESS_ESSID") != "" || f.get("MACVLAN_DEVICE") != "" || f.get("MACVTAP_DEVICE") != "":
			return ""
		}
		return Ethernet
	}
	switch t := strings.ToLower(f.get("TYPE")); {
	case t == "bond" || ndBool(f.get("BONDING_MASTER")) || f.get("BONDING_OPTS") != "":
		return Bond
	case t == "bridge":
		return Bridge
	case t == "vlan" || ndBool(f.get("VLAN")):
		return VLAN
	case t == "" || t == "ethernet":
		return Ethernet
	}
	return ""
}

func (s *icState) ifaces() []Iface {
	out := []Iface{}
	for _, n := range s.order {
		out = append(out, s.have[n])
	}
	return out
}

// Keys the tool edits; others stay and are listed as kept, but for these.
var (
	icRHELManaged = []string{"DEVICE", "NAME", "TYPE", "BOOTPROTO", "GATEWAY", "IPV6INIT", "IPV6_AUTOCONF", "DHCPV6C", "IPV6ADDR",
		"IPV6ADDR_SECONDARIES", "IPV6_DEFAULTGW", "DOMAIN", "MTU", "ONBOOT", "MASTER", "SLAVE", "BRIDGE", "BONDING_OPTS",
		"BONDING_MASTER", "VLAN", "VLAN_ID", "VID", "PHYSDEV", "STP"}
	icRHELQuiet = []string{"UUID", "NM_CONTROLLED", "DEFROUTE", "IPV4_FAILURE_FATAL", "IPV6_DEFROUTE", "IPV6_FAILURE_FATAL",
		"IPV6_ADDR_GEN_MODE", "PROXY_METHOD", "BROWSER_ONLY", "USERCTL", "PEERDNS", "PEERROUTES", "IPV6_PEERDNS", "IPV6_PEERROUTES", "DELAY"}
	icSUSEManaged = []string{"BOOTPROTO", "STARTMODE", "MTU", "BONDING_MASTER", "BONDING_MODULE_OPTS", "BRIDGE", "BRIDGE_PORTS",
		"BRIDGE_STP", "ETHERDEVICE", "VLAN_ID", "VLAN"}
	icSUSEQuiet = []string{"NAME", "USERCONTROL", "BRIDGE_FORWARDDELAY"}
	icAddrKeyRE = regexp.MustCompile(`^(IPADDR|PREFIX|NETMASK|PREFIXLEN|LABEL|BROADCAST|DNS)(_?[A-Za-z0-9]*)$`)
)

// icAddr is an address and the suffix of its keys: "" for IPADDR, "1"
// for IPADDR1 (Red Hat), "_0" for IPADDR_0 (SUSE).
type icAddr struct {
	sfx, addr string
}

// addrs lists the static IPv4 addresses (Red Hat) or all the addresses
// (SUSE) of an ifcfg, as the scripts read them.
func (s *icState) addrs(f *icFile) []icAddr {
	var out []icAddr
	if s.suse {
		for _, k := range f.keys() {
			sfx, ok := strings.CutPrefix(k, "IPADDR")
			if !ok || (sfx != "" && sfx[0] != '_') || f.get(k) == "" {
				continue
			}
			a := f.get(k)
			if !strings.Contains(a, "/") {
				a = eniPrefix(a, first(f.get("PREFIXLEN"+sfx), f.get("NETMASK"+sfx)), strings.Contains(a, ":"))
			}
			out = append(out, icAddr{sfx, a})
		}
		return out
	}
	for idx := -1; idx <= 255; idx++ {
		sfx := ""
		if idx >= 0 {
			sfx = strconv.Itoa(idx)
		}
		a := f.get("IPADDR" + sfx)
		if a == "" {
			if idx >= 2 {
				break
			}
			continue
		}
		out = append(out, icAddr{sfx, eniPrefix(a, first(f.get("PREFIX"+sfx), f.get("NETMASK"+sfx)), false)})
	}
	return out
}

func (s *icState) parse(name string) Iface {
	f := s.byName[name]
	i := Iface{Name: name, Kind: s.have[name].Kind}
	bp := strings.ToLower(f.get("BOOTPROTO"))
	if s.suse {
		i.DHCP4 = bp == "dhcp" || bp == "dhcp4" || strings.HasPrefix(bp, "dhcp+") || strings.HasPrefix(bp, "dhcp4+")
		i.DHCP6 = bp == "dhcp" || bp == "dhcp6" || bp == "auto6" || strings.HasPrefix(bp, "dhcp+")
		for _, a := range s.addrs(f) {
			i.Addrs = append(i.Addrs, a.addr)
		}
		switch strings.ToLower(f.get("STARTMODE")) {
		case "manual", "off":
			i.Down = true
		}
	} else {
		i.DHCP4 = bp == "dhcp" || bp == "bootp"
		if !i.DHCP4 {
			for _, a := range s.addrs(f) {
				i.Addrs = append(i.Addrs, a.addr)
			}
			i.Gateway4 = f.get("GATEWAY")
		}
		if ndBool(f.get("IPV6INIT")) {
			auto := f.get("IPV6_AUTOCONF")
			i.DHCP6 = ndBool(f.get("DHCPV6C")) || ndBool(auto) || (auto == "" && !ndBool(f.get("IPV6FORWARDING")))
			for _, a := range append([]string{f.get("IPV6ADDR")}, strings.Fields(f.get("IPV6ADDR_SECONDARIES"))...) {
				if a != "" {
					i.Addrs = append(i.Addrs, eniPrefix(a, "", true))
				}
			}
			i.Gateway6, _, _ = strings.Cut(f.get("IPV6_DEFAULTGW"), "%")
		}
		for n := 1; n <= 10; n++ {
			if d := f.get("DNS" + strconv.Itoa(n)); d != "" {
				i.DNS = append(i.DNS, d)
			}
		}
		if d := f.get("DOMAIN"); d != "" {
			i.Search = strings.Fields(d)
		}
		i.Down = strings.EqualFold(f.get("ONBOOT"), "no")
	}
	for k, a := range i.Addrs {
		if p, err := netip.ParsePrefix(a); err == nil {
			i.Addrs[k] = p.String()
		}
	}
	i.MTU, _ = strconv.Atoi(f.get("MTU"))
	rs, kept := s.routes(name, i.Addrs)
	for _, r := range rs {
		switch {
		case r.def && !strings.Contains(r.r.Via, ":") && i.Gateway4 == "":
			i.Gateway4 = r.r.Via
		case r.def && strings.Contains(r.r.Via, ":") && i.Gateway6 == "":
			i.Gateway6 = r.r.Via
		case r.def:
			kept++
		default:
			i.Routes = append(i.Routes, r.r)
		}
	}
	if kept > 0 {
		i.Kept = append(i.Kept, fmt.Sprintf("%d route nâng cao", kept))
	}
	switch i.Kind {
	case Bond:
		o := s.bondOpts(f)
		i.BondMode = first(bondModeNum[o["mode"]], o["mode"], "balance-rr")
		i.BondMiimon, _ = strconv.Atoi(o["miimon"])
		switch o["lacp_rate"] {
		case "1", "fast":
			i.BondLACP = "fast"
		case "0", "slow":
			i.BondLACP = "slow"
		}
		i.BondHash = o["xmit_hash_policy"]
		i.BondPrimary = o["primary"]
		i.BondUpDelay, _ = strconv.Atoi(o["updelay"])
		i.BondDownDelay, _ = strconv.Atoi(o["downdelay"])
		i.BondMinLinks, _ = strconv.Atoi(o["min_links"])
		i.BondFailMAC = failMAC(o["fail_over_mac"])
		var other []string
		for k := range o {
			if !slices.Contains(nmBondKnown, k) {
				other = append(other, "bond: "+k)
			}
		}
		slices.Sort(other)
		i.Kept = append(i.Kept, other...)
		i.Members = s.members(name, Bond)
	case Bridge:
		i.STP = ndBool(f.get(map[bool]string{true: "BRIDGE_STP", false: "STP"}[s.suse]))
		i.Members = s.members(name, Bridge)
	case VLAN:
		if s.suse {
			i.VLANLink = f.get("ETHERDEVICE")
		} else {
			i.VLANLink = f.get("PHYSDEV")
		}
		i.VLANID, _ = strconv.Atoi(first(f.get("VLAN_ID"), f.get("VID")))
		if m := vlanNameRE.FindStringSubmatch(name); m != nil {
			if i.VLANLink == "" {
				i.VLANLink = m[1]
			}
			if i.VLANID == 0 {
				i.VLANID, _ = strconv.Atoi(m[2] + m[3])
			}
		}
	}
	managed, quiet := icRHELManaged, icRHELQuiet
	if s.suse {
		managed, quiet = icSUSEManaged, icSUSEQuiet
	}
	for _, k := range f.keys() {
		if f.get(k) == "" || slices.Contains(managed, k) || slices.Contains(quiet, k) || icAddrKeyRE.MatchString(k) ||
			(s.suse && strings.HasPrefix(k, "BONDING_SLAVE")) {
			continue
		}
		i.Kept = append(i.Kept, k)
	}
	return i
}

func (s *icState) bondOpts(f *icFile) map[string]string {
	o := map[string]string{}
	for _, kv := range strings.Fields(f.get(map[bool]string{true: "BONDING_MODULE_OPTS", false: "BONDING_OPTS"}[s.suse])) {
		k, v, _ := strings.Cut(kv, "=")
		o[k] = v
	}
	return o
}

// members lists the ports of a bond or bridge.
func (s *icState) members(name string, kind Kind) []string {
	var out []string
	if s.suse {
		f := s.byName[name]
		if kind == Bridge {
			return strings.Fields(f.get("BRIDGE_PORTS"))
		}
		for _, k := range f.keys() {
			if strings.HasPrefix(k, "BONDING_SLAVE") && f.get(k) != "" {
				out = append(out, f.get(k))
			}
		}
		return out
	}
	for _, n := range s.order {
		f := s.byName[n]
		if (kind == Bond && f.get("MASTER") == name && ndBool(f.get("SLAVE"))) || (kind == Bridge && f.get("BRIDGE") == name) {
			out = append(out, n)
		}
	}
	return out
}

// icRoute is a route line the tool edits.
type icRoute struct {
	r   Route
	def bool
}

// routeFiles are the files with name's routes: route-NAME and
// route6-NAME, or ifroute-NAME.
func (s *icState) routeFiles(name string) []string {
	if s.suse {
		return []string{s.dir + "ifroute-" + name}
	}
	return []string{s.dir + "route-" + name, s.dir + "route6-" + name}
}

// routes reads the routes of name the tool can edit, and counts the
// others. On SUSE the shared routes file counts too: lines for name, and
// default routes for no interface whose gateway is in one of addrs.
func (s *icState) routes(name string, addrs []string) (out []icRoute, kept int) {
	for _, p := range s.routeFiles(name) {
		f := s.files[p]
		if f == nil {
			continue
		}
		if !s.suse && slices.ContainsFunc(f.lines, func(l *icLine) bool { return strings.HasPrefix(l.key, "ADDRESS") }) {
			for n := 0; ; n++ {
				a := f.get("ADDRESS" + strconv.Itoa(n))
				if a == "" {
					break
				}
				r := Route{To: eniPrefix(a, f.get("NETMASK"+strconv.Itoa(n)), false), Via: f.get("GATEWAY" + strconv.Itoa(n))}
				if r.Via == "" {
					kept++
					continue
				}
				out = append(out, icRoute{r: r})
			}
			continue
		}
		for _, l := range f.lines {
			if r, ok := s.routeLine(l.raw, name, false, nil); ok {
				out = append(out, r)
			} else if t := strings.TrimSpace(l.raw); t != "" && !strings.HasPrefix(t, "#") {
				kept++
			}
		}
	}
	if s.suse {
		if f := s.files[icSUSERoutes]; f != nil {
			for _, l := range f.lines {
				if r, ok := s.routeLine(l.raw, name, true, addrs); ok {
					out = append(out, r)
				}
			}
		}
	}
	return out, kept
}

// routeLine reads one route line for name. Red Hat: "10.0.0.0/8 via
// 10.1.1.1 [dev eth0] [metric 5]", "default via ...". SUSE: "10.0.0.0/8
// 10.1.1.1 - eth0 [metric 5]", "default 10.1.1.1 - -". shared is set for
// SUSE's shared routes file, whose default routes for no interface go
// to the interface with the gateway in one of shared.
func (s *icState) routeLine(line, name string, inShared bool, shared []string) (icRoute, bool) {
	t, _, _ := strings.Cut(line, "#")
	w := strings.Fields(t)
	var r icRoute
	if len(w) < 2 {
		return r, false
	}
	to := w[0]
	if s.suse {
		if len(w) < 4 {
			w = append(w, slices.Repeat([]string{"-"}, 4-len(w))...)
		}
		r.r.Via = w[1]
		mask, dev := w[2], w[3]
		if dev != name && dev != "-" {
			return r, false
		}
		if mask != "-" && !strings.Contains(to, "/") && to != "default" {
			to = eniPrefix(to, mask, strings.Contains(to, ":"))
		}
		rest := w[4:]
		for len(rest) >= 2 && rest[0] == "metric" {
			var err error
			if r.r.Metric, err = strconv.Atoi(rest[1]); err != nil {
				return r, false
			}
			rest = rest[2:]
		}
		if len(rest) > 0 {
			return r, false
		}
		if inShared && dev == "-" {
			gw, err := netip.ParseAddr(r.r.Via)
			if err != nil || !slices.ContainsFunc(shared, func(a string) bool {
				p, err := netip.ParsePrefix(a)
				return err == nil && p.Masked().Contains(gw)
			}) {
				return r, false
			}
		}
	} else {
		for k := 1; k+1 < len(w); k += 2 {
			switch w[k] {
			case "via":
				r.r.Via = w[k+1]
			case "dev":
				if w[k+1] != name {
					return r, false
				}
			case "metric":
				var err error
				if r.r.Metric, err = strconv.Atoi(w[k+1]); err != nil {
					return r, false
				}
			default:
				return r, false
			}
		}
		if len(w)%2 == 0 {
			return r, false
		}
	}
	if _, err := netip.ParseAddr(r.r.Via); err != nil {
		return r, false
	}
	if to == "default" || to == "0.0.0.0/0" || to == "::/0" {
		r.def = true
		return r, r.r.Metric == 0
	}
	if !strings.Contains(to, "/") {
		if a, err := netip.ParseAddr(to); err == nil {
			to = netip.PrefixFrom(a, a.BitLen()).String()
		}
	}
	p, err := netip.ParsePrefix(to)
	if err != nil {
		return r, false
	}
	r.r.To = p.String()
	return r, true
}

// file returns the file at p, made empty when there is none.
func (s *icState) file(p string) *icFile {
	if f := s.files[p]; f != nil {
		return f
	}
	f := &icFile{path: p, isNew: true, suse: s.suse}
	s.files[p] = f
	return f
}

// write changes name's ifcfg from old to f. member is the bond or
// bridge it belongs to, primary whether it is its bond's primary.
func (s *icState) write(old *Iface, f Iface, member *Iface) error {
	file := s.byName[f.Name]
	if file == nil {
		file = s.file(s.dir + "ifcfg-" + f.Name)
		s.byName[f.Name] = file
		if !s.suse {
			file.set("DEVICE", f.Name)
			file.set("NAME", f.Name)
			switch f.Kind {
			case Ethernet:
				file.set("TYPE", "Ethernet")
			case Bond:
				file.set("TYPE", "Bond")
			case Bridge:
				file.set("TYPE", "Bridge")
			}
		}
	}
	if old == nil {
		old = &Iface{Name: f.Name, Kind: f.Kind}
	}
	v4, v6 := splitFamilies(f.Addrs)
	if s.suse {
		if f.DHCP6 && len(f.Addrs) > 0 || f.DHCP4 && len(v6) > 0 {
			return fmt.Errorf("%s: wicked không kết hợp DHCP với IP tĩnh trong cùng một card (BOOTPROTO chỉ một kiểu)", f.Name)
		}
		if len(f.DNS) > 0 || len(f.Search) > 0 {
			return fmt.Errorf("%s: trên SUSE, DNS và search domain đặt chung cho cả máy (NETCONFIG_DNS_STATIC_SERVERS trong %s), không theo card; để trống ô DNS", f.Name, icSUSEConfig)
		}
		bp := "static"
		switch {
		case member != nil:
			bp = "none"
		case f.DHCP4 && f.DHCP6:
			bp = "dhcp"
		case f.DHCP4:
			bp = "dhcp4"
		case f.DHCP6:
			bp = "dhcp6"
		case len(f.Addrs) == 0 && strings.ToLower(file.get("BOOTPROTO")) == "none":
			bp = "none"
		}
		if strings.ToLower(file.get("BOOTPROTO")) != bp {
			file.set("BOOTPROTO", bp)
		}
		start := strings.ToLower(file.get("STARTMODE"))
		switch {
		case f.Down:
			if start != "manual" && start != "off" {
				file.set("STARTMODE", "manual")
			}
		case member != nil && member.Kind == Bond && start == "":
			file.set("STARTMODE", "hotplug")
		case start == "" || start == "manual" || start == "off":
			file.set("STARTMODE", "auto")
		}
	} else {
		bp := strings.ToLower(file.get("BOOTPROTO"))
		switch {
		case f.DHCP4 && bp != "dhcp":
			file.set("BOOTPROTO", "dhcp")
		case !f.DHCP4 && (bp == "dhcp" || bp == "bootp" || bp == ""):
			file.set("BOOTPROTO", "none")
		}
		switch on := file.get("ONBOOT"); {
		case f.Down:
			file.set("ONBOOT", "no")
		case strings.EqualFold(on, "no") || file.isNew:
			file.set("ONBOOT", "yes")
		}
		_, oldV6 := splitFamilies(old.Addrs)
		if f.DHCP6 != old.DHCP6 || !sameStrings(v6, oldV6) || f.Gateway6 != old.Gateway6 {
			if f.DHCP6 || len(v6) > 0 || f.Gateway6 != "" {
				file.set("IPV6INIT", "yes")
				file.set("IPV6_AUTOCONF", map[bool]string{true: "yes", false: "no"}[f.DHCP6])
				if !f.DHCP6 {
					file.set("DHCPV6C", "")
				}
			} else if file.get("IPV6INIT") != "" {
				file.set("IPV6INIT", "no")
				file.set("IPV6_AUTOCONF", "")
				file.set("DHCPV6C", "")
			}
			first6, rest6 := "", []string(nil)
			if len(v6) > 0 {
				first6, rest6 = v6[0], v6[1:]
			}
			file.set("IPV6ADDR", first6)
			file.set("IPV6ADDR_SECONDARIES", strings.Join(rest6, " "))
			file.set("IPV6_DEFAULTGW", f.Gateway6)
		}
		if !sameStrings(f.DNS, old.DNS) {
			for n := 1; n <= 10; n++ {
				file.set("DNS"+strconv.Itoa(n), "")
			}
			for n, d := range f.DNS {
				file.set("DNS"+strconv.Itoa(n+1), d)
			}
		}
		if !sameStrings(f.Search, old.Search) {
			file.set("DOMAIN", strings.Join(f.Search, " "))
		}
		if f.Gateway4 != old.Gateway4 || f.Gateway6 != old.Gateway6 || !sameRoutes(f.Routes, old.Routes) {
			// Default routes go in GATEWAY and IPV6_DEFAULTGW; writeRoutes
			// takes them out of the route files.
			file.set("GATEWAY", f.Gateway4)
			if f.Gateway6 != "" {
				file.set("IPV6INIT", "yes")
			}
			file.set("IPV6_DEFAULTGW", f.Gateway6)
		}
		master, slave, bridge := "", "", ""
		if member != nil && member.Kind == Bond {
			master, slave = member.Name, "yes"
		} else if member != nil {
			bridge = member.Name
		}
		if file.get("MASTER") != master || ndBool(file.get("SLAVE")) != (slave == "yes") {
			file.set("MASTER", master)
			file.set("SLAVE", slave)
		}
		if f.Kind != Bridge && file.get("BRIDGE") != bridge {
			file.set("BRIDGE", bridge)
		}
	}
	addrs := f.Addrs
	if !s.suse {
		addrs = v4
	}
	if !sameStrings(addrs, s.addrList(file)) {
		s.writeAddrs(file, addrs)
	}
	if f.MTU != old.MTU {
		file.set("MTU", optItoa(f.MTU))
	}
	switch f.Kind {
	case Bond:
		if s.suse {
			file.set("BONDING_MASTER", "yes")
			if !sameStrings(f.Members, s.members(f.Name, Bond)) {
				// The keys there keep their place; more get the next numbers.
				var keys []string
				for _, k := range file.keys() {
					if strings.HasPrefix(k, "BONDING_SLAVE") {
						keys = append(keys, k)
					}
				}
				for n, k := range keys {
					if n < len(f.Members) {
						file.set(k, f.Members[n])
					} else {
						file.set(k, "")
					}
				}
				next := 0
				for _, m := range f.Members[min(len(keys), len(f.Members)):] {
					for file.get(fmt.Sprintf("BONDING_SLAVE_%d", next)) != "" {
						next++
					}
					file.set(fmt.Sprintf("BONDING_SLAVE_%d", next), m)
				}
			}
		} else if file.isNew {
			file.set("BONDING_MASTER", "yes")
		}
		if !sameDevice(old, &f) || file.get(map[bool]string{true: "BONDING_MODULE_OPTS", false: "BONDING_OPTS"}[s.suse]) == "" {
			file.set(map[bool]string{true: "BONDING_MODULE_OPTS", false: "BONDING_OPTS"}[s.suse], s.bondOptString(file, f))
		}
	case Bridge:
		if s.suse {
			file.set("BRIDGE", "yes")
			if !sameStrings(f.Members, strings.Fields(file.get("BRIDGE_PORTS"))) {
				file.set("BRIDGE_PORTS", strings.Join(f.Members, " "))
			}
			if file.get("BRIDGE_FORWARDDELAY") == "" && file.isNew {
				file.set("BRIDGE_FORWARDDELAY", "0")
			}
			if f.STP != ndBool(file.get("BRIDGE_STP")) || file.get("BRIDGE_STP") == "" {
				file.set("BRIDGE_STP", map[bool]string{true: "on", false: "off"}[f.STP])
			}
			// wicked refuses STP with a forward delay under 2 seconds,
			// and YaST writes 0 for bridges without STP.
			if fd, err := strconv.ParseFloat(file.get("BRIDGE_FORWARDDELAY"), 64); f.STP && err == nil && fd < 2 {
				file.set("BRIDGE_FORWARDDELAY", "15")
			}
		} else if f.STP != ndBool(file.get("STP")) || file.get("STP") == "" {
			file.set("STP", map[bool]string{true: "yes", false: "no"}[f.STP])
		}
	case VLAN:
		id := strconv.Itoa(f.VLANID)
		if s.suse {
			file.set("ETHERDEVICE", f.VLANLink)
			file.set("VLAN_ID", id)
		} else {
			file.set("VLAN", "yes")
			file.set("PHYSDEV", f.VLANLink)
			file.set("VLAN_ID", id) // NetworkManager's name
			file.set("VID", id)     // the scripts'
		}
	}
	if f.Gateway4 != old.Gateway4 || f.Gateway6 != old.Gateway6 || !sameRoutes(f.Routes, old.Routes) {
		s.writeRoutes(f)
	}
	return nil
}

// addrList is what writeAddrs compares with: the addresses in the file's
// address keys.
func (s *icState) addrList(file *icFile) []string {
	var out []string
	for _, a := range s.addrs(file) {
		if p, err := netip.ParsePrefix(a.addr); err == nil {
			out = append(out, p.String())
		}
	}
	return out
}

// writeAddrs sets the address keys. SUSE: addresses that stay keep their
// keys, new ones take free suffixes. Red Hat reads IPADDR, IPADDR1, ...
// until a gap, so they are written again in order, in the style the file
// uses (IPADDR or IPADDR0 first).
func (s *icState) writeAddrs(file *icFile, addrs []string) {
	have := s.addrs(file)
	drop := func(sfx string) {
		for _, k := range []string{"IPADDR", "PREFIX", "NETMASK", "PREFIXLEN", "LABEL", "BROADCAST"} {
			file.set(k+sfx, "")
		}
	}
	if s.suse {
		var add []string
		for _, a := range addrs {
			if !slices.ContainsFunc(have, func(h icAddr) bool { return canonPrefix(h.addr) == a }) {
				add = append(add, a)
			}
		}
		used := map[string]bool{}
		for _, h := range have {
			switch {
			case slices.Contains(addrs, canonPrefix(h.addr)):
			case len(add) > 0: // a new address takes the old one's place
				file.set("IPADDR"+h.sfx, add[0])
				for _, k := range []string{"PREFIX", "NETMASK", "PREFIXLEN", "LABEL", "BROADCAST"} {
					file.set(k+h.sfx, "")
				}
				add = add[1:]
			default:
				drop(h.sfx)
				continue
			}
			used[h.sfx] = true
		}
		for _, a := range add {
			sfx := ""
			for n := 0; used[sfx]; n++ {
				sfx = fmt.Sprintf("_%d", n)
			}
			used[sfx] = true
			file.set("IPADDR"+sfx, a)
		}
		return
	}
	zero := slices.ContainsFunc(have, func(h icAddr) bool { return h.sfx == "0" })
	used := map[string]bool{}
	for n, a := range addrs {
		sfx := ""
		if n > 0 || zero {
			sfx = strconv.Itoa(n)
		}
		used[sfx] = true
		p, _ := netip.ParsePrefix(a)
		file.set("IPADDR"+sfx, p.Addr().String())
		file.set("PREFIX"+sfx, strconv.Itoa(p.Bits()))
		file.set("NETMASK"+sfx, "")
	}
	for _, h := range have {
		if !used[h.sfx] {
			drop(h.sfx)
		}
	}
}

func canonPrefix(a string) string {
	if p, err := netip.ParsePrefix(a); err == nil {
		return p.String()
	}
	return a
}

// bondOptString builds BONDING_OPTS: the tool's options, the others as
// they were, without those the mode does not use.
func (s *icState) bondOptString(file *icFile, f Iface) string {
	o := s.bondOpts(file)
	set := func(k, v string) {
		if v == "" || v == "0" {
			delete(o, k)
		} else {
			o[k] = v
		}
	}
	set("mode", f.BondMode)
	set("miimon", strconv.Itoa(f.BondMiimon))
	set("lacp_rate", f.BondLACP)
	set("xmit_hash_policy", f.BondHash)
	set("primary", f.BondPrimary)
	set("updelay", strconv.Itoa(f.BondUpDelay))
	set("downdelay", strconv.Itoa(f.BondDownDelay))
	set("min_links", strconv.Itoa(f.BondMinLinks))
	set("fail_over_mac", f.BondFailMAC)
	keys := make([]string, 0, len(o))
	for k := range o {
		if bondFits(k, f.BondMode) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	slices.SortStableFunc(keys, func(a, b string) int { return boolInt(b == "mode") - boolInt(a == "mode") })
	var parts []string
	for _, k := range keys {
		parts = append(parts, k+"="+o[k])
	}
	return strings.Join(parts, " ")
}

// writeRoutes rewrites the routes of f the tool edits, in its route
// files; other lines stay. A file left empty goes.
func (s *icState) writeRoutes(f Iface) {
	var lines4, lines6 []string
	if s.suse {
		for _, g := range []string{f.Gateway4, f.Gateway6} {
			if g != "" {
				lines4 = append(lines4, "default "+g+" - -")
			}
		}
		for _, r := range f.Routes {
			l := r.To + " " + r.Via + " - -"
			if r.Metric > 0 {
				l += " metric " + strconv.Itoa(r.Metric)
			}
			lines4 = append(lines4, l)
		}
		// The shared file loses this interface's routes the tool edits.
		if g := s.files[icSUSERoutes]; g != nil {
			old := s.have[f.Name]
			var out []*icLine
			for _, l := range g.lines {
				if _, ok := s.routeLine(l.raw, f.Name, true, old.Addrs); ok {
					g.dirty = true
					continue
				}
				out = append(out, l)
			}
			g.lines = out
		}
	} else {
		for _, r := range f.Routes {
			l := r.To + " via " + r.Via + " dev " + f.Name
			if r.Metric > 0 {
				l += " metric " + strconv.Itoa(r.Metric)
			}
			if strings.Contains(r.To, ":") {
				lines6 = append(lines6, l)
			} else {
				lines4 = append(lines4, l)
			}
		}
	}
	for k, p := range s.routeFiles(f.Name) {
		want := lines4
		if k == 1 {
			want = lines6
		}
		file := s.files[p]
		if file == nil && len(want) == 0 {
			continue
		}
		file = s.file(p)
		var out []*icLine
		if !s.suse && slices.ContainsFunc(file.lines, func(l *icLine) bool { return strings.HasPrefix(l.key, "ADDRESS") }) {
			// The ADDRESS0= form is written anew in the other one; routes
			// without a gateway, which the tool does not edit, too.
			var keep []*icLine
			for n := 0; file.get("ADDRESS"+strconv.Itoa(n)) != ""; n++ {
				if file.get("GATEWAY"+strconv.Itoa(n)) == "" {
					keep = append(keep, &icLine{raw: eniPrefix(file.get("ADDRESS"+strconv.Itoa(n)), file.get("NETMASK"+strconv.Itoa(n)), false) + " dev " + f.Name})
				}
			}
			file.lines = keep
		}
		for _, l := range file.lines {
			if _, ok := s.routeLine(l.raw, f.Name, false, nil); !ok {
				out = append(out, l)
			}
		}
		for _, w := range want {
			out = append(out, &icLine{raw: w})
		}
		file.lines, file.dirty = out, true
		if !slices.ContainsFunc(out, func(l *icLine) bool {
			return strings.TrimSpace(l.raw) != "" && !strings.HasPrefix(strings.TrimSpace(l.raw), "#")
		}) {
			file.gone = true
		}
	}
}

func (s *icState) plan(have, want []Iface) (*Plan, error) {
	p := &Plan{}
	masters := map[string]*Iface{}
	for i := range want {
		for _, m := range want[i].Members {
			masters[m] = &want[i]
		}
	}
	oldMasters := map[string]string{}
	for _, h := range have {
		for _, m := range h.Members {
			oldMasters[m] = h.Name
		}
	}
	var changed []string
	for _, f := range want {
		old := find(have, f.Name)
		if old != nil && old.Kind != f.Kind {
			return nil, fmt.Errorf("%s: không đổi loại card được", f.Name)
		}
		var m string
		if masters[f.Name] != nil {
			m = masters[f.Name].Name
		}
		if old != nil && sameConfig(old, &f) && m == oldMasters[f.Name] {
			continue
		}
		if err := s.write(old, f, masters[f.Name]); err != nil {
			return nil, err
		}
		changed = append(changed, f.Name)
	}
	// Ports new to a bond or bridge, not configured before.
	for _, f := range want {
		for _, m := range f.Members {
			if find(want, m) == nil && s.byName[m] == nil {
				if err := s.write(nil, Iface{Name: m, Kind: Ethernet}, masters[m]); err != nil {
					return nil, err
				}
				changed = append(changed, m)
			}
		}
	}
	var gone []string
	for _, h := range have {
		if find(want, h.Name) != nil {
			continue
		}
		gone = append(gone, h.Name)
		if f := s.byName[h.Name]; f != nil {
			f.gone = true
		}
		for _, rp := range s.routeFiles(h.Name) {
			if f := s.files[rp]; f != nil {
				f.gone = true
			}
		}
	}
	paths := make([]string, 0, len(s.files))
	for pth := range s.files {
		paths = append(paths, pth)
	}
	slices.Sort(paths)
	var written []string
	for _, pth := range paths {
		f := s.files[pth]
		switch {
		case f.gone && !f.isNew:
			p.Writes = append(p.Writes, Write{Path: pth, Old: f.old, Delete: true})
		case f.gone || !f.dirty:
		case f.isNew:
			p.Writes = append(p.Writes, Write{Path: pth, Data: []byte(f.render()), Mode: "644"})
			written = append(written, pth)
		default:
			if d := f.render(); d != string(f.old) {
				p.Writes = append(p.Writes, Write{Path: pth, Data: []byte(d), Old: f.old})
				written = append(written, pth)
			}
		}
	}
	if len(p.Writes) == 0 {
		return p, nil
	}
	// An interface whose files came out the same (only the order of its
	// addresses differed, say) is not taken down and up again.
	shared, own := false, map[string]bool{}
	for _, w := range p.Writes {
		b := path.Base(w.Path)
		n := ""
		for _, pre := range []string{"ifcfg-", "route-", "route6-", "ifroute-"} {
			if strings.HasPrefix(b, pre) {
				n = strings.TrimPrefix(b, pre)
				break
			}
		}
		if n == "" {
			shared = true
		}
		own[n] = true
	}
	if !shared {
		changed = slices.DeleteFunc(changed, func(n string) bool {
			m := ""
			if masters[n] != nil {
				m = masters[n].Name
			}
			return !own[n] && m == oldMasters[n]
		})
	}
	kindOf := func(n string) Kind {
		if f := find(want, n); f != nil {
			return f.Kind
		}
		if h := find(have, n); h != nil {
			return h.Kind
		}
		return Ethernet
	}
	rank := map[Kind]int{Ethernet: 0, Bond: 1, Bridge: 2, VLAN: 3}
	if s.suse {
		var check []string
		for _, w := range written {
			check = append(check, "-e "+Quote(path.Base(w)))
		}
		if len(check) > 0 {
			p.Verify = []string{"! wicked show-config all 2>&1 >/dev/null | grep -F " + strings.Join(check, " ")}
		}
		names := append(slices.Clone(changed), gone...)
		for i, n := range names {
			names[i] = Quote(n)
		}
		p.Post = append(p.Post, "wicked ifreload "+strings.Join(names, " "))
		for _, g := range gone {
			p.Post = append(p.Post, "ip link delete "+Quote(g)+" 2>/dev/null || true")
		}
		for _, n := range changed {
			if f := find(want, n); f != nil && f.Down {
				p.Post = append(p.Post, "wicked ifdown "+Quote(n)+" 2>/dev/null || true", "ip link set dev "+Quote(n)+" down 2>/dev/null || true")
			}
		}
		return p, nil
	}
	// Red Hat: down with the old files, up with the new ones. The ports of
	// a bond come up with it; those of a bridge join it on their own.
	var down []string
	for _, n := range append(slices.Clone(changed), gone...) {
		if find(have, n) != nil {
			down = append(down, n)
		}
	}
	slices.SortStableFunc(down, func(a, b string) int { return rank[kindOf(b)] - rank[kindOf(a)] })
	for _, n := range down {
		p.Pre = append(p.Pre, "ifdown "+Quote(n)+" 2>/dev/null || true")
		p.Undo = append(p.Undo, "ifup "+Quote(n)+" 2>/dev/null || true")
	}
	for _, f := range want {
		if old := find(have, f.Name); old != nil && (f.Kind == Bond || f.Kind == VLAN) && !sameDevice(old, &f) {
			p.Pre = append(p.Pre, "ip link delete "+Quote(f.Name)+" 2>/dev/null || true")
		}
	}
	for _, w := range written {
		if strings.HasPrefix(path.Base(w), "ifcfg-") {
			p.Verify = append(p.Verify, "sh -n "+Quote(w))
		}
	}
	for _, g := range gone {
		p.Post = append(p.Post, "ip link delete "+Quote(g)+" 2>/dev/null || true")
	}
	up := slices.Clone(changed)
	for _, f := range want { // a changed bond or bridge brings its ports back
		if slices.Contains(changed, f.Name) {
			for _, m := range f.Members {
				if !slices.Contains(up, m) {
					up = append(up, m)
				}
			}
		}
	}
	upRank := func(n string) int {
		if m := masters[n]; m != nil {
			if m.Kind == Bond {
				return -1 // with its bond
			}
			return 25 // after its bridge
		}
		return rank[kindOf(n)] * 10
	}
	slices.SortStableFunc(up, func(a, b string) int { return upRank(a) - upRank(b) })
	var shut []string
	for _, n := range up {
		f := find(want, n)
		switch {
		case upRank(n) < 0:
		case f != nil && f.Down:
			shut = append(shut, "ifdown "+Quote(n)+" 2>/dev/null || true", "ip link set dev "+Quote(n)+" down 2>/dev/null || true")
		case masters[n] != nil && find(want, masters[n].Name).Down:
		default:
			p.Post = append(p.Post, "ifup "+Quote(n))
		}
	}
	p.Post = append(p.Post, shut...)
	return p, nil
}
