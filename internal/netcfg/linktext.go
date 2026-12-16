package netcfg

import (
	"net/netip"
	"strconv"
	"strings"
)

// Without "ip -j" (BusyBox ip, iproute2 before 4.13 as on CentOS 7), the
// interfaces come from /sys/class/net, the VLANs from /proc/net/vlan/config
// and the addresses from "ip -o addr", which every ip prints. "ip -d -o
// link", where ip has -d, adds the kind of the virtual interfaces sysfs
// does not tell apart (dummy, veth). They are read into what "ip -j"
// would have given, so the rest does not know the difference.

// sysLinks reads the syslinks, vlans, iplinks and textaddrs sections of
// GatherScript. Wireless interfaces sysfs names by DEVTYPE go into wifi.
func sysLinks(sys, vlans, iplinks, addrs []string, wifi map[string]bool) ([]ipLink, []ipAddr) {
	type rec struct {
		name string
		kv   map[string]string
	}
	var recs []*rec
	for _, l := range sys {
		if n, ok := strings.CutPrefix(l, "@link "); ok {
			recs = append(recs, &rec{name: strings.TrimSpace(n), kv: map[string]string{}})
			continue
		}
		if k, v, ok := strings.Cut(l, "="); ok && len(recs) > 0 {
			recs[len(recs)-1].kv[k] = strings.TrimSpace(v)
		}
	}
	// "eth0.100       | 100  | eth0", after two header lines.
	vid, vpar := map[string]int{}, map[string]string{}
	for _, l := range vlans {
		f := strings.Split(l, "|")
		if len(f) != 3 {
			continue
		}
		if id, err := strconv.Atoi(strings.TrimSpace(f[1])); err == nil {
			n := strings.TrimSpace(f[0])
			vid[n], vpar[n] = id, strings.TrimSpace(f[2])
		}
	}
	details := map[string]ipDetail{}
	for _, l := range iplinks {
		if d, ok := parseIPDetail(l); ok {
			details[d.name] = d
		}
	}
	byIndex := map[string]string{}
	for _, r := range recs {
		byIndex[r.kv["ifindex"]] = r.name
	}
	var ls []ipLink
	for _, r := range recs {
		kv, d := r.kv, details[r.name]
		l := ipLink{Name: r.name, LinkType: "ether", Address: kv["address"], OperState: kv["operstate"], Master: kv["master"]}
		l.MTU, _ = strconv.Atoi(kv["mtu"])
		if kv["type"] == "772" {
			l.LinkType = "loopback"
		}
		if kv["carrier"] == "1" { // unreadable while the interface is down
			l.Flags = []string{"LOWER_UP"}
		}
		kind, data := d.kind, map[string]any{}
		switch {
		case kv["bond"] != "": // "802.3ad 4"
			kind = "bond"
			data["mode"], _, _ = strings.Cut(kv["bond"], " ")
		case kv["devtype"] == "vlan" || vid[r.name] > 0 || kind == "vlan":
			kind = "vlan"
			id := vid[r.name]
			if id == 0 {
				id = d.vlanID
			}
			data["id"] = float64(id)
			l.Link = first(vpar[r.name], d.parent)
			if l.Link == "" && kv["iflink"] != kv["ifindex"] {
				l.Link = byIndex[kv["iflink"]]
			}
		case kv["bridge"] == "1":
			kind = "bridge"
		case kv["devtype"] == "wlan":
			wifi[r.name] = true
		case kind == "" && kv["tun"] == "1":
			kind = "tun"
		}
		if kind != "" {
			l.LinkInfo = &ipLinkInfo{Kind: kind, Data: data}
		}
		ls = append(ls, l)
	}
	return ls, textAddrs(addrs)
}

// ipDetail is what a line of "ip -d -o link show" says beyond sysfs.
type ipDetail struct {
	name, parent, kind string
	vlanID             int
}

// parseIPDetail reads a line of "ip -d -o link show":
//
//	5: eth0.100@eth0: <...> mtu 1500 ...\    link/ether 02:.. brd ff:.. promiscuity 0 \    vlan protocol 802.1Q id 100 <REORDER_HDR> addrgenmode eui64 ...
//
// The part after the link/ line starts with the kind of a virtual
// interface; a physical one goes on with addrgenmode or its port role.
func parseIPDetail(line string) (ipDetail, bool) {
	var d ipDetail
	segs := strings.Split(line, `\`)
	f := strings.Fields(segs[0])
	if len(f) < 2 || !strings.HasSuffix(f[0], ":") {
		return d, false
	}
	d.name, d.parent, _ = strings.Cut(strings.TrimSuffix(f[1], ":"), "@")
	if strings.HasPrefix(d.parent, "if") || d.parent == "NONE" { // veth peer index
		d.parent = ""
	}
	for k := 1; k < len(segs); k++ {
		w := strings.Fields(segs[k])
		if len(w) == 0 || !strings.HasPrefix(w[0], "link/") {
			continue
		}
		if k+1 >= len(segs) {
			break
		}
		next := strings.Fields(segs[k+1])
		if len(next) == 0 || strings.HasSuffix(next[0], "_slave") || strings.HasSuffix(next[0], "_port") {
			break
		}
		switch next[0] {
		case "addrgenmode", "numtxqueues", "altname", "gso_max_size":
		default:
			d.kind = next[0]
		}
		if d.kind == "vlan" {
			for i := 0; i+1 < len(next); i++ {
				if next[i] == "id" {
					d.vlanID, _ = strconv.Atoi(next[i+1])
				}
			}
		}
		break
	}
	return d, true
}

// textAddrs reads "ip -o addr show": one address a line,
//
//	2: eth0    inet 10.0.0.5/24 brd 10.0.0.255 scope global dynamic eth0\       valid_lft 86000sec ...
//
// BusyBox prints the link lines too; they have no inet.
func textAddrs(lines []string) []ipAddr {
	var out []ipAddr
	at := map[string]int{}
	for _, l := range lines {
		head, _, _ := strings.Cut(l, `\`)
		f := strings.Fields(head)
		if len(f) < 4 || (f[2] != "inet" && f[2] != "inet6") {
			continue
		}
		name, _, _ := strings.Cut(strings.TrimSuffix(f[1], ":"), "@")
		ai := ipAddrInfo{Family: f[2]}
		if p, err := netip.ParsePrefix(f[3]); err == nil {
			ai.Local, ai.Prefix = p.Addr().String(), p.Bits()
		} else if a, err := netip.ParseAddr(f[3]); err == nil { // "10.0.0.1 peer 10.0.0.2/32"
			ai.Local, ai.Prefix = a.String(), a.BitLen()
		} else {
			continue
		}
		for i, x := range f {
			switch {
			case x == "scope" && i+1 < len(f):
				ai.Scope = f[i+1]
			case x == "dynamic":
				ai.Dynamic = true
			}
		}
		k, ok := at[name]
		if !ok {
			k = len(out)
			at[name] = k
			out = append(out, ipAddr{Name: name})
		}
		out[k].Addrs = append(out[k].Addrs, ai)
	}
	return out
}
