// Package netcfg reads and changes a Linux server's network configuration
// for the desktop app's network tool. It knows these ways servers keep
// that configuration: netplan (Ubuntu), NetworkManager (RHEL, Rocky,
// Alma), systemd-networkd (Arch, cloud images, servers without netplan)
// and ifupdown (Debian, Proxmox).
//
// The server side is plain shell run as root: Script gathers what the
// tool shows, Plan.Script makes the change. Parsing, editing and checking
// happen here, so they are tested without a server.
package netcfg

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Kind is what an interface is.
type Kind string

const (
	Ethernet Kind = "ethernet"
	Bond     Kind = "bond"
	VLAN     Kind = "vlan"
	Bridge   Kind = "bridge"
	Wifi     Kind = "wifi"
	Loopback Kind = "loopback"
	Other    Kind = "other" // veth, tun, docker bridges and the like
)

// Backend names, as Info.Backend reports them.
const (
	Netplan  = "netplan"
	NM       = "networkmanager"
	IfUpDown = "ifupdown"
	Networkd = "networkd"
	IfCfg    = "ifcfg"
)

// Link is an interface as the kernel shows it now.
type Link struct {
	Name     string   `json:"name"`
	Kind     Kind     `json:"kind"`
	Detail   string   `json:"detail"` // driver-ish detail: "veth", "dummy", "802.3ad", "vlan 100"
	MAC      string   `json:"mac"`
	State    string   `json:"state"` // up, down, unknown, lowerlayerdown, ...
	Carrier  bool     `json:"carrier"`
	Speed    int      `json:"speed"` // Mb/s, 0 when unknown
	MTU      int      `json:"mtu"`
	Master   string   `json:"master"` // bond or bridge it belongs to
	Addrs    []string `json:"addrs"`  // CIDR, link-local left out
	DHCP4    bool     `json:"dhcp4"`  // an IPv4 address came from DHCP
	DHCP6    bool     `json:"dhcp6"`  // an IPv6 address came from DHCPv6 or router adverts
	VLANLink string   `json:"vlan_link"`
	VLANID   int      `json:"vlan_id"`
}

// Route is a static route.
type Route struct {
	To     string `json:"to"`  // prefix
	Via    string `json:"via"` // next hop
	Metric int    `json:"metric"`
}

// Iface is an interface's saved configuration: what it gets on boot.
type Iface struct {
	Name     string   `json:"name"`
	Kind     Kind     `json:"kind"`
	DHCP4    bool     `json:"dhcp4"`
	DHCP6    bool     `json:"dhcp6"` // IPv6 from DHCPv6 or router adverts
	Addrs    []string `json:"addrs"` // static, CIDR, both families
	Gateway4 string   `json:"gateway4"`
	Gateway6 string   `json:"gateway6"`
	DNS      []string `json:"dns"`
	Search   []string `json:"search"`
	MTU      int      `json:"mtu"` // 0: leave as is
	Routes   []Route  `json:"routes"`

	Members []string `json:"members"` // bond and bridge ports

	BondMode      string `json:"bond_mode"`
	BondMiimon    int    `json:"bond_miimon"`
	BondLACP      string `json:"bond_lacp"`          // slow, fast; 802.3ad only
	BondHash      string `json:"bond_hash"`          // transmit hash policy
	BondPrimary   string `json:"bond_primary"`       // active-backup, balance-tlb, balance-alb
	BondUpDelay   int    `json:"bond_updelay"`       // ms, a multiple of miimon
	BondDownDelay int    `json:"bond_downdelay"`     // ms, a multiple of miimon
	BondMinLinks  int    `json:"bond_min_links"`     // 802.3ad only
	BondFailMAC   string `json:"bond_fail_over_mac"` // none, active, follow; active-backup only

	VLANLink string `json:"vlan_link"`
	VLANID   int    `json:"vlan_id"`

	STP bool `json:"stp"`

	// Down keeps the interface shut down, now and after a reboot.
	Down bool `json:"down"`

	// Kept is what the tool does not edit but leaves in place, shown so
	// nobody wonders where it went: "2 route nâng cao", "match".
	Kept []string `json:"kept,omitempty"`
}

// Info is what the network tool shows.
type Info struct {
	OS          string   `json:"os"`
	Backend     string   `json:"backend"`      // Netplan, NM, IfUpDown, Networkd or "" (none found)
	BackendName string   `json:"backend_name"` // for people: "netplan", "NetworkManager", "systemd-networkd"
	SSHAddr     string   `json:"ssh_addr"`     // the server address this SSH connection uses
	SSHIface    string   `json:"ssh_iface"`    // the interface holding it
	Links       []Link   `json:"links"`
	Ifaces      []Iface  `json:"ifaces"`
	Notes       []string `json:"notes"`
	Version     string   `json:"version"` // changes when the saved configuration does
}

// Bond modes, as the kernel names them.
var BondModes = []string{"balance-rr", "active-backup", "balance-xor", "broadcast", "802.3ad", "balance-tlb", "balance-alb"}

// BondHashes are the transmit hash policies.
var BondHashes = []string{"layer2", "layer2+3", "layer3+4", "encap2+3", "encap3+4"}

// BondFailMACs are the fail_over_mac policies.
var BondFailMACs = []string{"none", "active", "follow"}

// bondOnly lists the bonding options that only some modes use, by their
// kernel names, with those modes. A bond changing mode drops the ones the
// new mode does not use: some of them the kernel refuses outright, the
// others would sit in the file doing nothing.
var bondOnly = map[string][]string{
	"lacp_rate": {"802.3ad"}, "ad_select": {"802.3ad"}, "min_links": {"802.3ad"},
	"ad_actor_sys_prio": {"802.3ad"}, "ad_actor_system": {"802.3ad"}, "ad_user_port_key": {"802.3ad"},
	"xmit_hash_policy":  {"balance-xor", "802.3ad", "balance-tlb"},
	"primary":           {"active-backup", "balance-tlb", "balance-alb"},
	"primary_reselect":  {"active-backup", "balance-tlb", "balance-alb"},
	"fail_over_mac":     {"active-backup"},
	"packets_per_slave": {"balance-rr"},
	"lp_interval":       {"balance-tlb", "balance-alb"},
	"tlb_dynamic_lb":    {"balance-tlb"},
	"arp_interval":      arpModes, "arp_ip_target": arpModes, "arp_validate": arpModes, "arp_all_targets": arpModes, "arp_missed_max": arpModes,
}

// arpModes are the modes ARP monitoring works with.
var arpModes = []string{"balance-rr", "active-backup", "balance-xor", "broadcast"}

// bondFits reports whether a bond in mode uses the option (kernel name).
func bondFits(opt, mode string) bool {
	modes, ok := bondOnly[opt]
	return !ok || slices.Contains(modes, mode)
}

var (
	nameRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)
	domainRE = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,62})(\.[A-Za-z0-9_]([A-Za-z0-9_-]{0,62}))*\.?$`)
)

// IsVirtual reports whether the tool creates and deletes this kind.
func (k Kind) IsVirtual() bool { return k == Bond || k == VLAN || k == Bridge }

func (f *Iface) hasIP() bool {
	return f.DHCP4 || f.DHCP6 || len(f.Addrs) > 0 || f.Gateway4 != "" || f.Gateway6 != "" || len(f.Routes) > 0
}

// Check rejects configurations that make no sense, in Vietnamese. links
// are the server's interfaces now; have is the saved configuration.
func Check(want []Iface, links []Link, have []Iface) error {
	names := map[string]*Iface{}
	for i := range want {
		f := &want[i]
		if !nameRE.MatchString(f.Name) {
			return fmt.Errorf("tên card %q không hợp lệ (tối đa 15 ký tự: chữ, số, . _ -)", f.Name)
		}
		if names[f.Name] != nil {
			return fmt.Errorf("card %s bị khai báo hai lần", f.Name)
		}
		names[f.Name] = f
	}
	exists := func(n string) bool {
		return names[n] != nil || slices.ContainsFunc(links, func(l Link) bool { return l.Name == n })
	}
	kindOf := func(n string) Kind {
		if f := names[n]; f != nil {
			return f.Kind
		}
		for _, l := range links {
			if l.Name == n {
				return l.Kind
			}
		}
		return ""
	}
	owner := map[string]string{}
	for i := range want {
		f := &want[i]
		switch f.Kind {
		case Ethernet, Bond, VLAN, Bridge:
		default:
			return fmt.Errorf("%s: công cụ không cấu hình được loại card %q", f.Name, f.Kind)
		}
		if err := checkIP(f); err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		if f.MTU != 0 && (f.MTU < 68 || f.MTU > 65535) {
			return fmt.Errorf("%s: MTU phải từ 68 đến 65535", f.Name)
		}
		switch f.Kind {
		case Bond:
			if !slices.Contains(BondModes, f.BondMode) {
				return fmt.Errorf("%s: chế độ bond %q không hợp lệ", f.Name, f.BondMode)
			}
			if f.BondHash != "" && !slices.Contains(BondHashes, f.BondHash) {
				return fmt.Errorf("%s: hash policy %q không hợp lệ", f.Name, f.BondHash)
			}
			if f.BondLACP != "" && f.BondLACP != "slow" && f.BondLACP != "fast" {
				return fmt.Errorf("%s: LACP rate phải là slow hoặc fast", f.Name)
			}
			if f.BondLACP != "" && f.BondMode != "802.3ad" {
				return fmt.Errorf("%s: LACP rate chỉ dùng với chế độ 802.3ad", f.Name)
			}
			if f.BondMiimon < 0 || f.BondMiimon > 1000000 {
				return fmt.Errorf("%s: miimon không hợp lệ", f.Name)
			}
			if f.BondPrimary != "" && !slices.Contains(f.Members, f.BondPrimary) {
				return fmt.Errorf("%s: card chính %s không nằm trong bond", f.Name, f.BondPrimary)
			}
			for _, d := range []struct {
				name string
				ms   int
			}{{"up delay", f.BondUpDelay}, {"down delay", f.BondDownDelay}} {
				switch {
				case d.ms < 0 || d.ms > 1000000:
					return fmt.Errorf("%s: %s không hợp lệ", f.Name, d.name)
				case d.ms > 0 && f.BondMiimon == 0:
					return fmt.Errorf("%s: đặt %s thì phải đặt MII monitor", f.Name, d.name)
				case d.ms%max(f.BondMiimon, 1) != 0:
					return fmt.Errorf("%s: %s phải là bội số của MII monitor (%d ms)", f.Name, d.name, f.BondMiimon)
				}
			}
			if f.BondMinLinks < 0 || f.BondMinLinks > len(f.Members) {
				return fmt.Errorf("%s: min links phải từ 0 đến số card thành viên (%d)", f.Name, len(f.Members))
			}
			if f.BondFailMAC != "" && !slices.Contains(BondFailMACs, f.BondFailMAC) {
				return fmt.Errorf("%s: fail_over_mac %q không hợp lệ", f.Name, f.BondFailMAC)
			}
			if len(f.Members) == 0 {
				return fmt.Errorf("%s: chọn ít nhất một card thành viên cho bond", f.Name)
			}
		case VLAN:
			if f.VLANID < 1 || f.VLANID > 4094 {
				return fmt.Errorf("%s: VLAN ID phải từ 1 đến 4094", f.Name)
			}
			if !exists(f.VLANLink) {
				return fmt.Errorf("%s: card gốc %q không có", f.Name, f.VLANLink)
			}
			if k := kindOf(f.VLANLink); k != Ethernet && k != Bond && k != Bridge {
				return fmt.Errorf("%s: không đặt VLAN trên %s được", f.Name, f.VLANLink)
			}
			if names[f.VLANLink] != nil && slices.Contains(memberSet(want), f.VLANLink) {
				return fmt.Errorf("%s: %s đang là thành viên bond/bridge, đặt VLAN lên bond/bridge đó", f.Name, f.VLANLink)
			}
		}
		if f.Kind != Bond && f.Kind != Bridge && len(f.Members) > 0 {
			return fmt.Errorf("%s: chỉ bond và bridge có card thành viên", f.Name)
		}
		for _, m := range f.Members {
			if m == f.Name {
				return fmt.Errorf("%s không làm thành viên của chính nó được", f.Name)
			}
			if !exists(m) {
				return fmt.Errorf("%s: card thành viên %q không có", f.Name, m)
			}
			if o := owner[m]; o != "" {
				return fmt.Errorf("%s đang là thành viên của %s, không vào %s được nữa", m, o, f.Name)
			}
			owner[m] = f.Name
			k := kindOf(m)
			if f.Kind == Bond && k != Ethernet {
				return fmt.Errorf("%s: bond chỉ gồm card vật lý (%s là %s)", f.Name, m, k)
			}
			if f.Kind == Bridge && k != Ethernet && k != Bond && k != VLAN {
				return fmt.Errorf("%s: không đưa %s (%s) vào bridge được", f.Name, m, k)
			}
		}
	}
	for m, o := range owner {
		if f := names[m]; f != nil && f.hasIP() {
			return fmt.Errorf("%s là thành viên của %s nên không được có IP riêng; đặt IP trên %s", m, o, o)
		}
		if f := names[m]; f != nil && f.Down {
			return fmt.Errorf("%s là thành viên của %s nên không tắt riêng được; bỏ nó khỏi %s hoặc tắt %s", m, o, o, o)
		}
	}
	for _, h := range have {
		if names[h.Name] == nil && !h.Kind.IsVirtual() {
			return fmt.Errorf("%s: chỉ xoá được bond, VLAN, bridge", h.Name)
		}
	}
	for i := range want {
		f := &want[i]
		if f.Kind == VLAN && !exists(f.VLANLink) {
			return fmt.Errorf("%s: card gốc %s đã bị xoá", f.Name, f.VLANLink)
		}
	}
	return nil
}

func memberSet(want []Iface) []string {
	var out []string
	for _, f := range want {
		out = append(out, f.Members...)
	}
	return out
}

func checkIP(f *Iface) error {
	v4, v6 := 0, 0
	for _, a := range f.Addrs {
		p, err := netip.ParsePrefix(a)
		if err != nil || p.Bits() == 0 {
			return fmt.Errorf("địa chỉ %q phải có dạng IP/prefix, ví dụ 192.168.1.10/24", a)
		}
		if p.Addr().Is4() {
			v4++
		} else {
			v6++
		}
	}
	if f.DHCP4 && v4 > 0 {
		return fmt.Errorf("đã bật DHCP thì không đặt thêm IPv4 tĩnh")
	}
	if f.Gateway4 != "" {
		a, err := netip.ParseAddr(f.Gateway4)
		if err != nil || !a.Is4() {
			return fmt.Errorf("gateway IPv4 %q không hợp lệ", f.Gateway4)
		}
		if v4 == 0 {
			return fmt.Errorf("có gateway IPv4 thì phải có IPv4 tĩnh")
		}
	}
	if f.Gateway6 != "" {
		a, err := netip.ParseAddr(f.Gateway6)
		if err != nil || !a.Is6() || a.Is4In6() {
			return fmt.Errorf("gateway IPv6 %q không hợp lệ", f.Gateway6)
		}
	}
	for _, d := range f.DNS {
		if _, err := netip.ParseAddr(d); err != nil {
			return fmt.Errorf("DNS %q không phải địa chỉ IP", d)
		}
	}
	for _, s := range f.Search {
		if !domainRE.MatchString(s) || len(s) > 253 {
			return fmt.Errorf("search domain %q không hợp lệ", s)
		}
	}
	for _, r := range f.Routes {
		p, err := netip.ParsePrefix(r.To)
		if err != nil {
			return fmt.Errorf("route đích %q phải có dạng mạng/prefix", r.To)
		}
		v, err := netip.ParseAddr(r.Via)
		if err != nil || v.Is4() != p.Addr().Is4() {
			return fmt.Errorf("route %s: next hop %q không hợp lệ", r.To, r.Via)
		}
		if p.Bits() == 0 {
			return fmt.Errorf("route mặc định thì nhập vào ô gateway")
		}
		if r.Metric < 0 {
			return fmt.Errorf("route %s: metric không được âm", r.To)
		}
	}
	return nil
}

func sameStrings(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return slices.Equal(a, b)
}

func sameRoutes(a, b []Route) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	return slices.Equal(a, b)
}

// splitFamilies returns the IPv4 and IPv6 addresses of a list.
func splitFamilies(addrs []string) (v4, v6 []string) {
	for _, a := range addrs {
		if strings.Contains(a, ":") {
			v6 = append(v6, a)
		} else {
			v4 = append(v4, a)
		}
	}
	return
}

func find(list []Iface, name string) *Iface {
	for i := range list {
		if list[i].Name == name {
			return &list[i]
		}
	}
	return nil
}
