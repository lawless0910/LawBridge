package netcfg

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// netplan keeps its configuration in /etc/netplan/*.yaml, read in name
// order; a later file overrides the keys an earlier one set for the same
// interface. Edits go to the first file that defines the interface, and
// the keys changed are dropped from the others, so the result does not
// depend on merging. Comments and keys the tool does not know stay.

var npSections = []struct {
	key  string
	kind Kind
}{{"ethernets", Ethernet}, {"bonds", Bond}, {"vlans", VLAN}, {"bridges", Bridge}}

func npSection(k Kind) string {
	for _, s := range npSections {
		if s.kind == k {
			return s.key
		}
	}
	return ""
}

// Keys the tool edits; anything else is left alone.
var npManaged = []string{"activation-mode", "dhcp4", "dhcp6", "addresses", "gateway4", "gateway6", "routes", "nameservers", "mtu", "interfaces", "parameters", "id", "link"}

// Bond parameters the tool edits, and the kernel names of those that only
// some modes use (see bondOnly).
var npBondKnown = []string{"mode", "mii-monitor-interval", "lacp-rate", "transmit-hash-policy", "primary", "up-delay", "down-delay", "min-links", "fail-over-mac-policy"}

var npBondKernel = map[string]string{
	"lacp-rate": "lacp_rate", "ad-select": "ad_select", "min-links": "min_links", "transmit-hash-policy": "xmit_hash_policy",
	"primary": "primary", "primary-reselect-policy": "primary_reselect", "fail-over-mac-policy": "fail_over_mac",
	"packets-per-slave": "packets_per_slave", "packets-per-member": "packets_per_slave", "learn-packet-interval": "lp_interval",
	"arp-interval": "arp_interval", "arp-ip-targets": "arp_ip_target", "arp-validate": "arp_validate", "arp-all-targets": "arp_all_targets",
}

// Keys that are fine to leave and not worth mentioning.
var npQuiet = []string{"renderer", "optional", "dhcp-identifier", "match", "set-name"}

const npNewFile = "/etc/netplan/01-network.yaml"

type npFile struct {
	path   string
	doc    *yaml.Node
	old    []byte
	indent int
	dirty  bool
	isNew  bool
}

type npDef struct {
	file *npFile
	sec  *yaml.Node // the section mapping ("ethernets: ...")
	node *yaml.Node // the interface's mapping
}

type npIface struct {
	id   string
	kind Kind
	defs []npDef
	f    Iface
}

type netplanState struct {
	files    []*npFile
	list     []*npIface // in order of first definition
	byName   map[string]*npIface
	byID     map[string]*npIface
	renderer string
	notes    []string
}

func (n *netplanState) defines() bool { return len(n.list) > 0 }

func (n *netplanState) ifaces() []Iface {
	out := []Iface{}
	for _, i := range n.list {
		out = append(out, i.f)
	}
	return out
}

func readNetplan(files map[string]File, paths []string, links []Link) (*netplanState, error) {
	n := &netplanState{byName: map[string]*npIface{}, byID: map[string]*npIface{}}
	for _, p := range paths {
		f := &npFile{path: p, old: files[p].Data, indent: yamlIndent(files[p].Data)}
		var doc yaml.Node
		if err := yaml.Unmarshal(files[p].Data, &doc); err != nil {
			return nil, fmt.Errorf("đọc %s: %v", p, err)
		}
		f.doc = &doc
		n.files = append(n.files, f)
		net := mapGet(docRoot(&doc), "network")
		if net == nil || net.Kind != yaml.MappingNode {
			continue
		}
		if r := mapGet(net, "renderer"); r != nil {
			n.renderer = r.Value
		}
		for _, s := range npSections {
			sec := mapGet(net, s.key)
			if sec == nil || sec.Kind != yaml.MappingNode {
				continue
			}
			for k := 0; k+1 < len(sec.Content); k += 2 {
				id, node := sec.Content[k].Value, sec.Content[k+1]
				if node.Kind != yaml.MappingNode { // "eth0: {}" is a mapping; null is not
					node.Kind, node.Tag, node.Value, node.Style = yaml.MappingNode, "!!map", "", yaml.FlowStyle
				}
				i := n.byID[s.key+"/"+id]
				if i == nil {
					i = &npIface{id: id, kind: s.kind}
					n.byID[s.key+"/"+id] = i
					n.list = append(n.list, i)
				}
				i.defs = append(i.defs, npDef{file: f, sec: sec, node: node})
			}
		}
		for _, other := range []string{"wifis", "tunnels", "vrfs", "modems", "dummy-devices", "virtual-ethernets", "nm-devices"} {
			if mapGet(net, other) != nil {
				n.notes = append(n.notes, fmt.Sprintf("%s có mục %q: công cụ không sửa phần này, giữ nguyên.", p, other))
			}
		}
	}
	// Device names first: members and VLAN links refer to netplan IDs.
	for _, i := range n.list {
		i.f.Name = n.deviceName(i, links)
		n.byName[i.f.Name] = i
	}
	for _, i := range n.list {
		i.f = n.parse(i)
	}
	return n, nil
}

// deviceName is the interface an ID configures: its set-name, a match on
// one name or MAC address, or the ID itself.
func (n *netplanState) deviceName(i *npIface, links []Link) string {
	if v := n.get(i, "set-name"); v != nil && v.Value != "" {
		return v.Value
	}
	if m := n.get(i, "match"); m != nil {
		if v := mapGet(m, "name"); v != nil && !strings.ContainsAny(v.Value, "*?[") {
			return v.Value
		}
		if v := mapGet(m, "macaddress"); v != nil {
			for _, l := range links {
				if strings.EqualFold(l.MAC, v.Value) {
					return l.Name
				}
			}
		}
	}
	return i.id
}

// get returns the value of key for i, from the last file that sets it.
func (n *netplanState) get(i *npIface, key string) *yaml.Node {
	var v *yaml.Node
	for _, d := range i.defs {
		if x := mapGet(d.node, key); x != nil {
			v = x
		}
	}
	return v
}

func (n *netplanState) nameOf(id string) string {
	for _, s := range npSections {
		if i := n.byID[s.key+"/"+id]; i != nil {
			return i.f.Name
		}
	}
	return id
}

func (n *netplanState) idOf(name string) string {
	if i := n.byName[name]; i != nil {
		return i.id
	}
	return name
}

func (n *netplanState) parse(i *npIface) Iface {
	f := Iface{Name: i.f.Name, Kind: i.kind}
	f.DHCP4 = yamlBool(n.get(i, "dhcp4"))
	f.DHCP6 = yamlBool(n.get(i, "dhcp6"))
	for _, a := range seqItems(n.get(i, "addresses")) {
		if a.Kind == yaml.MappingNode && len(a.Content) > 0 { // "- 10.0.0.1/24: {label: x}"
			f.Addrs = append(f.Addrs, a.Content[0].Value)
		} else if a.Kind == yaml.ScalarNode {
			f.Addrs = append(f.Addrs, a.Value)
		}
	}
	if v := n.get(i, "gateway4"); v != nil {
		f.Gateway4 = v.Value
	}
	if v := n.get(i, "gateway6"); v != nil {
		f.Gateway6 = v.Value
	}
	kept := 0
	for _, r := range seqItems(n.get(i, "routes")) {
		rt, def, ok := npRoute(r)
		switch {
		case !ok:
			kept++
		case def && !strings.Contains(rt.Via, ":") && f.Gateway4 == "":
			f.Gateway4 = rt.Via
		case def && strings.Contains(rt.Via, ":") && f.Gateway6 == "":
			f.Gateway6 = rt.Via
		case def:
			kept++
		default:
			f.Routes = append(f.Routes, rt)
		}
	}
	if kept > 0 {
		f.Kept = append(f.Kept, fmt.Sprintf("%d route nâng cao", kept))
	}
	if ns := n.get(i, "nameservers"); ns != nil {
		f.DNS = scalars(mapGet(ns, "addresses"))
		f.Search = scalars(mapGet(ns, "search"))
	}
	if v := n.get(i, "mtu"); v != nil {
		f.MTU, _ = strconv.Atoi(v.Value)
	}
	for _, m := range scalars(n.get(i, "interfaces")) {
		f.Members = append(f.Members, n.nameOf(m))
	}
	params := n.get(i, "parameters")
	pv := func(k string) string {
		if v := mapGet(params, k); v != nil {
			return v.Value
		}
		return ""
	}
	if v := n.get(i, "activation-mode"); v != nil {
		if v.Value == "off" {
			f.Down = true
		} else {
			f.Kept = append(f.Kept, "activation-mode: "+v.Value)
		}
	}
	keptParams := func(known ...string) {
		for k := 0; params != nil && params.Kind == yaml.MappingNode && k+1 < len(params.Content); k += 2 {
			if key := params.Content[k].Value; !slices.Contains(known, key) {
				f.Kept = append(f.Kept, "parameters: "+key)
			}
		}
	}
	switch i.kind {
	case Bond:
		f.BondMode = pv("mode")
		if f.BondMode == "" {
			f.BondMode = "balance-rr"
		}
		f.BondMiimon = npMs(pv("mii-monitor-interval"))
		f.BondLACP = pv("lacp-rate")
		f.BondHash = pv("transmit-hash-policy")
		if p := pv("primary"); p != "" {
			f.BondPrimary = n.nameOf(p)
		}
		f.BondUpDelay = npMs(pv("up-delay"))
		f.BondDownDelay = npMs(pv("down-delay"))
		f.BondMinLinks, _ = strconv.Atoi(pv("min-links"))
		f.BondFailMAC = pv("fail-over-mac-policy")
		keptParams(npBondKnown...)
	case Bridge:
		f.STP = true // netplan's default
		if v := mapGet(params, "stp"); v != nil {
			f.STP = yamlBool(v)
		}
		keptParams("stp")
	case VLAN:
		if v := n.get(i, "id"); v != nil {
			f.VLANID, _ = strconv.Atoi(v.Value)
		}
		if v := n.get(i, "link"); v != nil {
			f.VLANLink = n.nameOf(v.Value)
		}
	}
	seen := map[string]bool{}
	for _, d := range i.defs {
		for k := 0; k+1 < len(d.node.Content); k += 2 {
			key := d.node.Content[k].Value
			if !slices.Contains(npManaged, key) && !slices.Contains(npQuiet, key) && !seen[key] {
				seen[key] = true
				f.Kept = append(f.Kept, key)
			}
		}
	}
	return f
}

// npRoute reads a route the tool can edit: only to, via and metric. def
// says it is a default route.
func npRoute(r *yaml.Node) (rt Route, def, ok bool) {
	if r.Kind != yaml.MappingNode {
		return rt, false, false
	}
	for k := 0; k+1 < len(r.Content); k += 2 {
		v := r.Content[k+1].Value
		switch r.Content[k].Value {
		case "to":
			rt.To = v
		case "via":
			rt.Via = v
		case "metric":
			rt.Metric, _ = strconv.Atoi(v)
		default:
			return rt, false, false
		}
	}
	if rt.To == "" || rt.Via == "" {
		return rt, false, false
	}
	def = rt.To == "default" || rt.To == "0.0.0.0/0" || rt.To == "::/0"
	if def && rt.Metric != 0 {
		return rt, false, false
	}
	return rt, def, true
}

func (n *netplanState) plan(have, want []Iface) (*Plan, error) {
	p := &Plan{}
	for _, f := range want {
		// A VLAN needs its link in netplan; adding the link here would
		// take away the address it gets from elsewhere.
		if f.Kind == VLAN && n.byName[f.VLANLink] == nil && find(want, f.VLANLink) == nil {
			return nil, fmt.Errorf("%s: card gốc %s chưa được netplan quản lý; cấu hình %s trước", f.Name, f.VLANLink, f.VLANLink)
		}
	}
	// before runs ahead of netplan apply, after once it is done.
	var before, after []string
	for _, f := range want {
		old := find(have, f.Name)
		switch {
		case old == nil:
			n.add(f)
		case old.Kind != f.Kind:
			return nil, fmt.Errorf("%s: không đổi loại card được", f.Name)
		case !sameConfig(old, &f):
			n.update(n.byName[f.Name], old, f)
		}
		for _, m := range f.Members { // netplan wants members defined
			if n.byName[m] == nil {
				n.add(Iface{Name: m, Kind: Ethernet})
			}
		}
		if old == nil {
			if f.Down {
				after = append(after, "ip link set dev "+Quote(f.Name)+" down 2>/dev/null || true")
			}
			continue
		}
		// networkd does not change a bond or VLAN that exists: it is made
		// anew, its members joining again. A bridge is changed in place,
		// so the VMs' ports on it stay.
		remade := false
		switch {
		case f.Kind == Bridge && f.STP != old.STP:
			after = append(after, fmt.Sprintf("ip link set dev %s type bridge stp_state %d", Quote(f.Name), boolInt(f.STP)))
		case (f.Kind == Bond || f.Kind == VLAN) && !sameDevice(old, &f):
			before = append(before, "ip link delete "+Quote(f.Name)+" 2>/dev/null || true")
			remade = true
		}
		for _, m := range old.Members { // nor does it let go of a member
			if !remade && !slices.Contains(f.Members, m) {
				before = append(before, "ip link set dev "+Quote(m)+" nomaster 2>/dev/null || true")
			}
		}
		if f.Down != old.Down {
			after = append(after, "ip link set dev "+Quote(f.Name)+map[bool]string{true: " down", false: " up"}[f.Down]+" 2>/dev/null || true")
		}
	}
	for _, h := range have {
		if find(want, h.Name) != nil {
			continue
		}
		i := n.byName[h.Name]
		if i == nil {
			continue
		}
		for _, d := range i.defs {
			mapDel(d.sec, i.id)
			d.file.dirty = true
		}
		// netplan apply leaves deleted virtual devices in place.
		before = append(before, "ip link delete "+Quote(h.Name)+" 2>/dev/null || true")
	}
	p.Post = before
	for _, f := range n.files {
		if !f.dirty {
			continue
		}
		npTidy(f.doc)
		data, err := yamlEncode(f.doc, f.indent)
		if err != nil {
			return nil, err
		}
		w := Write{Path: f.path, Data: data, Mode: "600"}
		if !f.isNew {
			w.Old = f.old
		}
		p.Writes = append(p.Writes, w)
	}
	if len(p.Writes) > 0 {
		p.Verify = []string{"netplan generate"}
		p.Post = append(p.Post, "netplan apply")
		p.Post = append(p.Post, after...)
	}
	for _, f := range n.files {
		if f.dirty && (strings.Contains(f.path, "cloud-init") || bytes.Contains(f.old, []byte("cloud-init"))) {
			p.Warnings = append(p.Warnings, f.path+" do cloud-init tạo. Nếu cloud-init còn quản lý mạng, nó có thể ghi đè file này khi khởi động lại; để tắt, tạo /etc/cloud/cloud.cfg.d/99-disable-network-config.cfg với nội dung: network: {config: disabled}")
		}
	}
	return p, nil
}

// target is the file new definitions go to: the first one with a
// "network:" mapping, or a new file.
func (n *netplanState) target() (*npFile, *yaml.Node) {
	for _, f := range n.files {
		if net := mapGet(docRoot(f.doc), "network"); net != nil && net.Kind == yaml.MappingNode {
			return f, net
		}
	}
	doc := &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	net := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapSet(doc.Content[0], "network", net)
	mapSet(net, "version", intNode(2))
	f := &npFile{path: npNewFile, doc: doc, indent: 2, isNew: true}
	n.files = append(n.files, f)
	return f, net
}

func (n *netplanState) add(f Iface) {
	file, net := n.target()
	key := npSection(f.Kind)
	sec := mapGet(net, key)
	if sec == nil || sec.Kind != yaml.MappingNode {
		sec = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		if mapGet(net, key) != nil {
			mapSet(net, key, sec) // "bonds:" with nothing after it
		} else {
			npInsertSection(net, key, sec)
		}
	}
	node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapSet(sec, f.Name, node)
	file.dirty = true
	i := &npIface{id: f.Name, kind: f.Kind, defs: []npDef{{file: file, sec: sec, node: node}}, f: Iface{Name: f.Name, Kind: f.Kind}}
	n.byName[f.Name], n.byID[key+"/"+f.Name] = i, i
	n.list = append(n.list, i)
	empty := Iface{Name: f.Name, Kind: f.Kind}
	if f.Kind == Bridge {
		empty.STP = true
	}
	if f.Kind == Bond {
		empty.BondMode = "balance-rr"
	}
	n.update(i, &empty, f)
}

// npInsertSection puts a new section after the ones the file has, so
// "bonds" lands next to "ethernets" rather than after "version".
func npInsertSection(net *yaml.Node, key string, sec *yaml.Node) {
	at := -1
	for k := 0; k+1 < len(net.Content); k += 2 {
		if npSection(npKind(net.Content[k].Value)) != "" {
			at = k + 2
		}
	}
	if at < 0 {
		mapSet(net, key, sec)
		return
	}
	net.Content = slices.Insert(net.Content, at, strNode(key), sec)
}

func npKind(section string) Kind {
	for _, s := range npSections {
		if s.key == section {
			return s.kind
		}
	}
	return ""
}

// update writes the fields of f that differ from old.
func (n *netplanState) update(i *npIface, old *Iface, f Iface) {
	main := i.defs[0]
	set := func(key string, v *yaml.Node) {
		for k, d := range i.defs {
			if k > 0 && mapGet(d.node, key) != nil {
				mapDel(d.node, key)
				d.file.dirty = true
			}
		}
		if v == nil {
			mapDel(main.node, key)
		} else {
			if o := mapGet(main.node, key); o != nil && o.Kind == v.Kind {
				v.Style = o.Style // keep [flow] or block style
			}
			mapSet(main.node, key, v)
		}
		main.file.dirty = true
	}
	if f.DHCP4 != old.DHCP4 {
		set("dhcp4", optBool(f.DHCP4))
	}
	if f.DHCP6 != old.DHCP6 {
		set("dhcp6", optBool(f.DHCP6))
	}
	if !sameStrings(f.Addrs, old.Addrs) {
		set("addresses", n.addrSeq(i, f.Addrs))
	}
	if f.Gateway4 != old.Gateway4 || f.Gateway6 != old.Gateway6 || !sameRoutes(f.Routes, old.Routes) {
		var items []*yaml.Node
		for _, r := range seqItems(n.get(i, "routes")) { // routes the tool does not edit stay
			if _, _, ok := npRoute(r); !ok {
				items = append(items, r)
			}
		}
		for _, gw := range []string{f.Gateway4, f.Gateway6} {
			if gw != "" {
				items = append(items, mapNode("to", strNode("default"), "via", strNode(gw)))
			}
		}
		for _, r := range f.Routes {
			m := mapNode("to", strNode(r.To), "via", strNode(r.Via))
			if r.Metric > 0 {
				mapSet(m, "metric", intNode(r.Metric))
			}
			items = append(items, m)
		}
		set("gateway4", nil)
		set("gateway6", nil)
		set("routes", seqOrNil(items))
	}
	if !sameStrings(f.DNS, old.DNS) || !sameStrings(f.Search, old.Search) {
		var ns *yaml.Node
		if len(f.DNS) > 0 || len(f.Search) > 0 {
			ns = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if len(f.DNS) > 0 {
				mapSet(ns, "addresses", strSeq(f.DNS))
			}
			if len(f.Search) > 0 {
				mapSet(ns, "search", strSeq(f.Search))
			}
		}
		set("nameservers", ns)
	}
	if f.MTU != old.MTU {
		set("mtu", optInt(f.MTU))
	}
	if !sameStrings(f.Members, old.Members) {
		ids := make([]string, len(f.Members))
		for k, m := range f.Members {
			ids[k] = n.idOf(m)
		}
		set("interfaces", seqOrNil(strSeq(ids).Content))
	}
	switch f.Kind {
	case Bond, Bridge:
		params := n.get(i, "parameters")
		var p *yaml.Node
		if params != nil {
			p = cloneNode(params)
		} else {
			p = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		}
		changed := false
		put := func(key string, v *yaml.Node) {
			changed = true
			if v == nil {
				mapDel(p, key)
			} else {
				mapSet(p, key, v)
			}
		}
		if f.Kind == Bond {
			if f.BondMode != old.BondMode {
				put("mode", strNode(f.BondMode))
			}
			if f.BondMiimon != old.BondMiimon {
				put("mii-monitor-interval", optInt(f.BondMiimon))
			}
			if f.BondLACP != old.BondLACP {
				put("lacp-rate", optStr(f.BondLACP))
			}
			if f.BondHash != old.BondHash {
				put("transmit-hash-policy", optStr(f.BondHash))
			}
			if f.BondPrimary != old.BondPrimary {
				if f.BondPrimary == "" {
					put("primary", nil)
				} else {
					put("primary", strNode(n.idOf(f.BondPrimary)))
				}
			}
			if f.BondUpDelay != old.BondUpDelay {
				put("up-delay", optInt(f.BondUpDelay))
			}
			if f.BondDownDelay != old.BondDownDelay {
				put("down-delay", optInt(f.BondDownDelay))
			}
			if f.BondMinLinks != old.BondMinLinks {
				put("min-links", optInt(f.BondMinLinks))
			}
			if f.BondFailMAC != old.BondFailMAC {
				put("fail-over-mac-policy", optStr(f.BondFailMAC))
			}
			// What the mode does not use goes, the tool's or not.
			for k := 0; k+1 < len(p.Content); {
				if opt, ok := npBondKernel[p.Content[k].Value]; ok && !bondFits(opt, f.BondMode) {
					p.Content = slices.Delete(p.Content, k, k+2)
					changed = true
					continue
				}
				k += 2
			}
		} else if f.STP != old.STP {
			put("stp", boolNode(f.STP))
		}
		if changed {
			if len(p.Content) == 0 {
				p = nil
			}
			set("parameters", p)
		}
	case VLAN:
		if f.VLANID != old.VLANID {
			set("id", intNode(f.VLANID))
		}
		if f.VLANLink != old.VLANLink {
			set("link", strNode(n.idOf(f.VLANLink)))
		}
	}
	if f.Down != old.Down {
		var v *yaml.Node
		if f.Down {
			// networkd keeps it down, also after a reboot. Quoted: YAML 1.1
			// reads a bare off as false.
			v = strNode("off")
			v.Style = yaml.DoubleQuotedStyle
		}
		set("activation-mode", v)
	}
}

// npTidy readies a changed file for writing: sections and interfaces
// written on one line ("bonds: {bond0: {...}}", "eth0: {dhcp4: true}")
// go to block style, as netplan's own files are, and sections left empty
// ("vlans: {}") go. Interfaces already in block style keep the style of
// what the tool did not touch, so the diff shows only the change.
func npTidy(doc *yaml.Node) {
	root := docRoot(doc)
	net := mapGet(root, "network")
	if net == nil || net.Kind != yaml.MappingNode {
		return
	}
	root.Style &^= yaml.FlowStyle
	net.Style &^= yaml.FlowStyle
	for _, s := range npSections {
		sec := mapGet(net, s.key)
		switch {
		case sec == nil:
		case len(sec.Content) == 0:
			mapDel(net, s.key)
		case sec.Style&yaml.FlowStyle != 0:
			blockStyle(sec)
		default:
			for k := 1; k < len(sec.Content); k += 2 {
				if d := sec.Content[k]; d.Style&yaml.FlowStyle != 0 {
					blockStyle(d)
				}
			}
		}
	}
}

// blockStyle has n written in block style; empty mappings and lists stay
// {} and [].
func blockStyle(n *yaml.Node) {
	if n.Kind != yaml.MappingNode && n.Kind != yaml.SequenceNode {
		return
	}
	if len(n.Content) == 0 {
		n.Style |= yaml.FlowStyle
		return
	}
	n.Style &^= yaml.FlowStyle
	for _, c := range n.Content {
		blockStyle(c)
	}
}

// npMs reads a netplan time span in milliseconds: "100", "100ms", "1s".
func npMs(s string) int {
	s = strings.TrimSpace(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "ms"):
		s = strings.TrimSuffix(s, "ms")
	case strings.HasSuffix(s, "s"):
		s, mult = strings.TrimSuffix(s, "s"), 1000
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || v < 0 {
		return 0
	}
	return int(v*mult + 0.5)
}

// addrSeq builds "addresses", keeping the options of addresses that stay.
func (n *netplanState) addrSeq(i *npIface, addrs []string) *yaml.Node {
	if len(addrs) == 0 {
		return nil
	}
	old := seqItems(n.get(i, "addresses"))
	s := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, a := range addrs {
		item := strNode(a)
		for _, o := range old {
			if o.Kind == yaml.MappingNode && len(o.Content) > 0 && o.Content[0].Value == a {
				item = o
			}
		}
		s.Content = append(s.Content, item)
	}
	return s
}

// YAML helpers.

func docRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return nil
}

func mapGet(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for k := 0; k+1 < len(m.Content); k += 2 {
		if m.Content[k].Value == key {
			return m.Content[k+1]
		}
	}
	return nil
}

func mapSet(m *yaml.Node, key string, v *yaml.Node) {
	for k := 0; k+1 < len(m.Content); k += 2 {
		if m.Content[k].Value == key {
			m.Content[k+1] = v
			return
		}
	}
	m.Content = append(m.Content, strNode(key), v)
}

func mapDel(m *yaml.Node, key string) {
	if m == nil {
		return
	}
	for k := 0; k+1 < len(m.Content); k += 2 {
		if m.Content[k].Value == key {
			m.Content = append(m.Content[:k], m.Content[k+2:]...)
			return
		}
	}
}

func mapNode(kv ...any) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for k := 0; k+1 < len(kv); k += 2 {
		mapSet(m, kv[k].(string), kv[k+1].(*yaml.Node))
	}
	return m
}

func seqItems(s *yaml.Node) []*yaml.Node {
	if s == nil || s.Kind != yaml.SequenceNode {
		return nil
	}
	return s.Content
}

func scalars(s *yaml.Node) []string {
	var out []string
	for _, x := range seqItems(s) {
		if x.Kind == yaml.ScalarNode {
			out = append(out, x.Value)
		}
	}
	return out
}

func strNode(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s} }
func intNode(n int) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(n)}
}
func boolNode(b bool) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(b)}
}

func optBool(b bool) *yaml.Node {
	if !b {
		return nil
	}
	return boolNode(true)
}

func optInt(n int) *yaml.Node {
	if n == 0 {
		return nil
	}
	return intNode(n)
}

func optStr(s string) *yaml.Node {
	if s == "" {
		return nil
	}
	return strNode(s)
}

func strSeq(l []string) *yaml.Node {
	s := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, x := range l {
		s.Content = append(s.Content, strNode(x))
	}
	return s
}

func seqOrNil(items []*yaml.Node) *yaml.Node {
	if len(items) == 0 {
		return nil
	}
	return &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: items}
}

func cloneNode(n *yaml.Node) *yaml.Node {
	c := *n
	c.Content = slices.Clone(n.Content)
	return &c
}

func yamlBool(n *yaml.Node) bool {
	if n == nil {
		return false
	}
	switch strings.ToLower(n.Value) {
	case "true", "yes", "on", "y":
		return true
	}
	return false
}

// yamlIndent guesses the indentation a file uses, to write it back alike.
func yamlIndent(b []byte) int {
	for _, l := range strings.Split(string(b), "\n") {
		t := strings.TrimLeft(l, " ")
		if t != "" && t != l && !strings.HasPrefix(t, "#") {
			if n := len(l) - len(t); n >= 2 && n <= 8 {
				return n
			}
		}
	}
	return 2
}

func yamlEncode(doc *yaml.Node, indent int) ([]byte, error) {
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(indent)
	if err := e.Encode(doc); err != nil {
		return nil, err
	}
	e.Close()
	return b.Bytes(), nil
}
