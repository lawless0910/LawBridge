package netcfg

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// NetworkManager is changed through nmcli: "connection modify" for what
// changed, "connection add" for new interfaces and ports, then
// "connection up" to apply. nmcli checks each command as a whole.

type nmConn struct {
	uuid, id, typ, ifname, master, slaveType, device string
	props                                            map[string]string
}

func parseNM(lines []string) []nmConn {
	var out []nmConn
	var cur *nmConn
	for _, l := range lines {
		if u, ok := strings.CutPrefix(l, "@conn "); ok {
			out = append(out, nmConn{uuid: strings.TrimSpace(u), props: map[string]string{}})
			cur = &out[len(out)-1]
			continue
		}
		if cur == nil {
			continue
		}
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.NewReplacer(`\:`, ":", `\\`, `\`).Replace(v)
		if v == "--" {
			v = ""
		}
		if _, dup := cur.props[k]; !dup {
			cur.props[k] = v
		}
	}
	for i := range out {
		c := &out[i]
		c.id = c.props["connection.id"]
		c.typ = c.props["connection.type"]
		c.ifname = c.props["connection.interface-name"]
		c.master = first(c.props["connection.master"], c.props["connection.controller"])
		c.slaveType = first(c.props["connection.slave-type"], c.props["connection.port-type"])
		c.device = c.props["GENERAL.DEVICES"]
	}
	return out
}

func first(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

var nmKinds = map[string]Kind{"802-3-ethernet": Ethernet, "bond": Bond, "vlan": VLAN, "bridge": Bridge}
var nmTypes = map[Kind]string{Ethernet: "ethernet", Bond: "bond", VLAN: "vlan", Bridge: "bridge"}

// nmDevice is the interface a connection is for.
func nmDevice(c *nmConn, links []Link) string {
	if c.ifname != "" {
		return c.ifname
	}
	if c.device != "" {
		return c.device
	}
	if mac := c.props["802-3-ethernet.mac-address"]; mac != "" {
		for _, l := range links {
			if strings.EqualFold(l.MAC, mac) {
				return l.Name
			}
		}
	}
	return ""
}

// nmMain picks, for each interface, the connection that configures it:
// the active one, or else the first. Ports are left out.
func nmMain(conns []nmConn, links []Link) (names []string, byName map[string]*nmConn) {
	byName = map[string]*nmConn{}
	for i := range conns {
		c := &conns[i]
		if _, ok := nmKinds[c.typ]; !ok || c.master != "" {
			continue
		}
		n := nmDevice(c, links)
		if n == "" {
			continue
		}
		if o := byName[n]; o == nil {
			names = append(names, n)
			byName[n] = c
		} else if o.device == "" && c.device != "" {
			byName[n] = c
		}
	}
	return names, byName
}

func nmIfaces(conns []nmConn, links []Link) []Iface {
	names, byName := nmMain(conns, links)
	out := []Iface{}
	for _, n := range names {
		out = append(out, nmIface(n, byName[n], conns, links))
	}
	return out
}

func nmIface(name string, c *nmConn, conns []nmConn, links []Link) Iface {
	p := c.props
	f := Iface{Name: name, Kind: nmKinds[c.typ]}
	switch p["ipv4.method"] {
	case "auto":
		f.DHCP4 = true
	case "manual":
		f.Addrs = append(f.Addrs, nmList(p["ipv4.addresses"])...)
		f.Gateway4 = p["ipv4.gateway"]
	}
	switch p["ipv6.method"] {
	case "auto", "dhcp":
		f.DHCP6 = true
	case "manual":
		f.Addrs = append(f.Addrs, nmList(p["ipv6.addresses"])...)
		f.Gateway6 = p["ipv6.gateway"]
	}
	f.DNS = append(nmList(p["ipv4.dns"]), nmList(p["ipv6.dns"])...)
	f.Search = nmList(p["ipv4.dns-search"])
	for _, s := range nmList(p["ipv6.dns-search"]) {
		if !slices.Contains(f.Search, s) {
			f.Search = append(f.Search, s)
		}
	}
	r4, k4 := nmRoutes(p["ipv4.routes"])
	r6, k6 := nmRoutes(p["ipv6.routes"])
	f.Routes = append(r4, r6...)
	if k4+k6 > 0 {
		f.Kept = append(f.Kept, fmt.Sprintf("%d route nâng cao", k4+k6))
	}
	f.MTU, _ = strconv.Atoi(p["802-3-ethernet.mtu"])
	f.Down = p["connection.autoconnect"] == "no"
	switch f.Kind {
	case Bond:
		o := nmBondOptions(p["bond.options"])
		f.BondMode = first(bondModeNum[o["mode"]], o["mode"], "balance-rr")
		f.BondMiimon, _ = strconv.Atoi(o["miimon"])
		switch o["lacp_rate"] {
		case "1", "fast":
			f.BondLACP = "fast"
		case "0", "slow":
			f.BondLACP = "slow"
		}
		f.BondHash = o["xmit_hash_policy"]
		f.BondPrimary = o["primary"]
		f.BondUpDelay, _ = strconv.Atoi(o["updelay"])
		f.BondDownDelay, _ = strconv.Atoi(o["downdelay"])
		f.BondMinLinks, _ = strconv.Atoi(o["min_links"])
		f.BondFailMAC = failMAC(o["fail_over_mac"])
		var other []string
		for k := range o {
			if !slices.Contains(nmBondKnown, k) {
				other = append(other, "bond: "+k)
			}
		}
		slices.Sort(other)
		f.Kept = append(f.Kept, other...)
	case Bridge:
		f.STP = p["bridge.stp"] != "no"
	case VLAN:
		f.VLANID, _ = strconv.Atoi(p["vlan.id"])
		f.VLANLink = p["vlan.parent"]
		for i := range conns { // the parent may be a connection UUID
			if conns[i].uuid == f.VLANLink {
				f.VLANLink = nmDevice(&conns[i], links)
			}
		}
	}
	if f.Kind == Bond || f.Kind == Bridge {
		for i := range conns {
			pc := &conns[i]
			if nmIsPortOf(pc, c, name) {
				if d := nmDevice(pc, links); d != "" && !slices.Contains(f.Members, d) {
					f.Members = append(f.Members, d)
				}
			}
		}
	}
	return f
}

func nmIsPortOf(port, master *nmConn, name string) bool {
	return port.master != "" && (port.master == name || port.master == master.uuid || port.master == master.id)
}

func nmList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

var nmPrettyRouteRE = regexp.MustCompile(`\{([^}]*)\}`)

// nmRoutes reads ipv4.routes or ipv6.routes: "dest nh metric" items
// split by commas, or "{ ip = dest, nh = x, mt = n }" from some versions.
// Routes with more than that are counted, not edited.
func nmRoutes(s string) (rs []Route, kept int) {
	var items [][]string
	if strings.Contains(s, "ip =") {
		for _, m := range nmPrettyRouteRE.FindAllStringSubmatch(s, -1) {
			kv := map[string]string{}
			for _, part := range strings.Split(m[1], ",") {
				k, v, _ := strings.Cut(part, "=")
				kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
			item := []string{kv["ip"], kv["nh"], kv["mt"]}
			if len(kv) > 3 {
				item = append(item, "extra")
			}
			items = append(items, item)
		}
	} else {
		for _, x := range nmList(s) {
			items = append(items, strings.Fields(x))
		}
	}
	for _, it := range items {
		if len(it) < 2 || len(it) > 3 || it[1] == "" {
			kept++
			continue
		}
		r := Route{To: it[0], Via: it[1]}
		if len(it) == 3 && it[2] != "" {
			var err error
			if r.Metric, err = strconv.Atoi(it[2]); err != nil {
				kept++
				continue
			}
		}
		if !strings.Contains(r.To, "/") {
			if a, err := netip.ParseAddr(r.To); err == nil {
				r.To = netip.PrefixFrom(a, a.BitLen()).String()
			}
		}
		rs = append(rs, r)
	}
	return rs, kept
}

// Bond options the tool edits; others stay, unless the mode does not use
// them.
var nmBondKnown = []string{"mode", "miimon", "lacp_rate", "xmit_hash_policy", "primary", "updelay", "downdelay", "min_links", "fail_over_mac"}

func nmBondOptions(s string) map[string]string {
	o := map[string]string{}
	for _, kv := range nmList(s) {
		k, v, _ := strings.Cut(kv, "=")
		o[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return o
}

// nmProps is the connection settings for f, as nmcli takes them. c is the
// existing connection, for what f does not say (methods kept as they are,
// bond options the tool does not edit).
func nmProps(f *Iface, c *nmConn) map[string]string {
	cur := map[string]string{}
	if c != nil {
		cur = c.props
	}
	p := map[string]string{}
	v4, v6 := splitFamilies(f.Addrs)
	d4, d6 := splitFamilies(f.DNS)
	var r4, r6 []string
	for _, r := range f.Routes {
		s := r.To + " " + r.Via
		if r.Metric > 0 {
			s += " " + strconv.Itoa(r.Metric)
		}
		if strings.Contains(r.To, ":") {
			r6 = append(r6, s)
		} else {
			r4 = append(r4, s)
		}
	}
	switch {
	case f.DHCP4:
		p["ipv4.method"] = "auto"
	case len(v4) > 0:
		p["ipv4.method"] = "manual"
	case slices.Contains([]string{"disabled", "link-local", "shared"}, cur["ipv4.method"]):
		p["ipv4.method"] = cur["ipv4.method"]
	default:
		p["ipv4.method"] = "disabled"
	}
	switch {
	case len(v6) > 0:
		p["ipv6.method"] = "manual"
	case f.DHCP6 && cur["ipv6.method"] == "dhcp":
		p["ipv6.method"] = "dhcp"
	case f.DHCP6:
		p["ipv6.method"] = "auto"
	case slices.Contains([]string{"ignore", "disabled", "link-local"}, cur["ipv6.method"]):
		p["ipv6.method"] = cur["ipv6.method"]
	default:
		p["ipv6.method"] = "disabled"
	}
	p["ipv4.addresses"] = strings.Join(v4, ",")
	p["ipv4.gateway"] = f.Gateway4
	p["ipv4.dns"] = strings.Join(d4, ",")
	p["ipv4.dns-search"] = strings.Join(f.Search, ",")
	p["ipv4.routes"] = strings.Join(r4, ",")
	p["ipv6.addresses"] = strings.Join(v6, ",")
	p["ipv6.gateway"] = f.Gateway6
	p["ipv6.dns"] = strings.Join(d6, ",")
	p["ipv6.routes"] = strings.Join(r6, ",")
	p["802-3-ethernet.mtu"] = strconv.Itoa(f.MTU)
	p["connection.autoconnect"] = map[bool]string{true: "no", false: "yes"}[f.Down]
	switch f.Kind {
	case Bond:
		o := nmBondOptions(cur["bond.options"])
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
		for k := range o {
			if !bondFits(k, f.BondMode) {
				delete(o, k) // nmcli refuses some, the rest do nothing
			}
		}
		keys := make([]string, 0, len(o))
		for k := range o {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		slices.SortStableFunc(keys, func(a, b string) int { // mode first, as nmcli prints it
			return boolInt(b == "mode") - boolInt(a == "mode")
		})
		var parts []string
		for _, k := range keys {
			parts = append(parts, k+"="+o[k])
		}
		p["bond.options"] = strings.Join(parts, ",")
	case Bridge:
		p["bridge.stp"] = map[bool]string{true: "yes", false: "no"}[f.STP]
	case VLAN:
		p["vlan.parent"] = f.VLANLink
		p["vlan.id"] = strconv.Itoa(f.VLANID)
	}
	return p
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nmArgs turns settings into nmcli arguments, in a stable order.
func nmArgs(p map[string]string, only func(k string) bool) string {
	keys := make([]string, 0, len(p))
	for k := range p {
		if only(k) {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(" " + k + " " + Quote(p[k]))
	}
	return b.String()
}

func nmPlan(conns []nmConn, have, want []Iface, links []Link) (*Plan, error) {
	p := &Plan{}
	_, byName := nmMain(conns, links)
	ids := map[string]bool{}
	for _, c := range conns {
		ids[c.id] = true
	}
	newName := func(n string) string {
		for k := 2; ids[n]; k++ {
			n = fmt.Sprintf("%s-%d", strings.TrimSuffix(n, fmt.Sprintf("-%d", k-1)), k)
		}
		ids[n] = true
		return n
	}
	var del, change, up, upPorts, shut []string
	portsOf := func(master *nmConn, name string) []*nmConn {
		var out []*nmConn
		for i := range conns {
			if master != nil && nmIsPortOf(&conns[i], master, name) {
				out = append(out, &conns[i])
			}
		}
		return out
	}
	// connsFor lists the connections, ports included, of a device.
	connsFor := func(dev string) []*nmConn {
		var out []*nmConn
		for i := range conns {
			if nmDevice(&conns[i], links) == dev {
				out = append(out, &conns[i])
			}
		}
		return out
	}
	deleted := map[string]bool{}
	delConn := func(c *nmConn) {
		if !deleted[c.uuid] {
			deleted[c.uuid] = true
			del = append(del, "nmcli connection delete "+c.uuid)
		}
	}
	rank := map[Kind]int{Ethernet: 0, Bond: 1, Bridge: 2, VLAN: 3}
	order := slices.Clone(want)
	slices.SortStableFunc(order, func(a, b Iface) int { return rank[a.Kind] - rank[b.Kind] })
	members := map[string]bool{}
	for _, f := range want {
		for _, m := range f.Members {
			members[m] = true
		}
	}
	for _, f := range order {
		old := find(have, f.Name)
		c := byName[f.Name]
		if members[f.Name] && f.Kind == Ethernet { // a port connection, made with its bond or bridge
			continue
		}
		if old != nil && old.Kind != f.Kind {
			return nil, fmt.Errorf("%s: không đổi loại card được", f.Name)
		}
		if old != nil && sameConfig(old, &f) {
			continue
		}
		props := nmProps(&f, c)
		ref := ""
		if old == nil || c == nil {
			name := newName(f.Name)
			cmd := fmt.Sprintf("nmcli connection add type %s con-name %s ifname %s", nmTypes[f.Kind], Quote(name), Quote(f.Name))
			cmd += nmArgs(props, func(k string) bool {
				v := props[k]
				return v != "" && !(k == "802-3-ethernet.mtu" && v == "0") && !(k == "connection.autoconnect" && v == "yes")
			})
			change = append(change, cmd)
			ref = Quote(name)
		} else {
			before := nmProps(old, c)
			args := nmArgs(props, func(k string) bool { return props[k] != before[k] })
			if args != "" {
				change = append(change, "nmcli connection modify "+c.uuid+args)
			}
			ref = c.uuid
		}
		// Shut down: not autoconnected (above), and taken down now.
		if f.Down {
			shut = append(shut, "nmcli device disconnect "+Quote(f.Name)+" 2>/dev/null || true")
		} else {
			up = append(up, "nmcli connection up "+ref)
		}
		if f.Kind != Bond && f.Kind != Bridge {
			continue
		}
		var oldMembers []string
		wasDown := false
		if old != nil {
			oldMembers, wasDown = old.Members, old.Down
		}
		// A port coming up would bring its bond or bridge up with it.
		portAuto := map[bool]string{true: "no", false: "yes"}[f.Down]
		for _, pc := range portsOf(c, f.Name) {
			if !slices.Contains(f.Members, nmDevice(pc, links)) || wasDown == f.Down {
				continue
			}
			change = append(change, "nmcli connection modify "+pc.uuid+" connection.autoconnect "+portAuto)
			if !f.Down {
				upPorts = append(upPorts, "nmcli connection up "+pc.uuid)
			}
		}
		for _, m := range oldMembers {
			if slices.Contains(f.Members, m) {
				continue
			}
			for _, pc := range portsOf(c, f.Name) {
				if nmDevice(pc, links) != m {
					continue
				}
				if pc.typ == "802-3-ethernet" {
					delConn(pc)
				} else { // a bond or VLAN leaving a bridge keeps its connection
					change = append(change, "nmcli connection modify "+pc.uuid+" connection.master '' connection.slave-type '' ipv4.method disabled ipv6.method disabled")
				}
			}
		}
		for _, m := range f.Members {
			if slices.Contains(oldMembers, m) {
				continue
			}
			if mc := byName[m]; mc != nil && mc.typ != "802-3-ethernet" {
				change = append(change, fmt.Sprintf("nmcli connection modify %s connection.master %s connection.slave-type %s", mc.uuid, Quote(f.Name), f.Kind))
				if !f.Down {
					upPorts = append(upPorts, "nmcli connection up "+mc.uuid)
				}
				continue
			}
			for _, mc := range connsFor(m) { // its own IP settings, or a port of something else
				delConn(mc)
			}
			name := newName(f.Name + "-port-" + m)
			cmd := fmt.Sprintf("nmcli connection add type ethernet con-name %s ifname %s master %s slave-type %s", Quote(name), Quote(m), Quote(f.Name), f.Kind)
			if f.Down {
				change = append(change, cmd+" connection.autoconnect no")
				continue
			}
			change = append(change, cmd)
			upPorts = append(upPorts, "nmcli connection up "+Quote(name))
		}
	}
	for _, h := range have {
		if find(want, h.Name) != nil {
			continue
		}
		c := byName[h.Name]
		for _, pc := range portsOf(c, h.Name) {
			delConn(pc)
		}
		delConn(c)
	}
	p.Post = slices.Concat(del, change, up, upPorts, shut)
	return p, nil
}
