package netcfg

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// link is a compact interface description for fake gather output.
type link struct {
	name, kind, mac, master string
	addrs                   []string
}

// gather builds what GatherScript would print.
func gather(tools []string, links []link, files map[string]string, nm string) string {
	var ls, as []map[string]any
	var sys []string
	for _, l := range links {
		j := map[string]any{"ifname": l.name, "link_type": "ether", "address": l.mac, "operstate": "UP", "mtu": 1500, "flags": []string{"UP", "LOWER_UP"}}
		if l.master != "" {
			j["master"] = l.master
		}
		phys := "0"
		switch l.kind {
		case "":
			phys = "1"
		case "lo":
			j["link_type"] = "loopback"
		default:
			j["linkinfo"] = map[string]any{"info_kind": l.kind, "info_data": map[string]any{"mode": "802.3ad", "id": 20}}
		}
		ls = append(ls, j)
		var ai []map[string]any
		for _, a := range l.addrs {
			ip, n, _ := strings.Cut(a, "/")
			fam := "inet"
			if strings.Contains(ip, ":") {
				fam = "inet6"
			}
			var bits int
			fmt.Sscan(n, &bits)
			ai = append(ai, map[string]any{"family": fam, "local": ip, "prefixlen": bits, "scope": "global"})
		}
		as = append(as, map[string]any{"ifname": l.name, "addr_info": ai})
		sys = append(sys, fmt.Sprintf("%s 1000 0 %s", l.name, phys))
	}
	lj, _ := json.Marshal(ls)
	aj, _ := json.Marshal(as)
	var b strings.Builder
	fmt.Fprintf(&b, "@@os\nTest Linux\n@@links\n%s\n@@addrs\n%s\n@@sys\n%s\n@@tools\n%s\n@@files\n", lj, aj, strings.Join(sys, "\n"), strings.Join(tools, "\n"))
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		fmt.Fprintf(&b, "@file 600 %s\n%s\n", p, base64.StdEncoding.EncodeToString([]byte(files[p])))
	}
	fmt.Fprintf(&b, "@@nm\n%s@@end\n", nm)
	return b.String()
}

func parse(t *testing.T, out string) *Snapshot {
	t.Helper()
	s, err := Parse(out, "10.0.0.9 50000 10.0.0.5 22")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// reparse applies a plan's writes to the snapshot's files and reads them
// back, as the server would after the change.
func reparse(t *testing.T, s *Snapshot, p *Plan, tools []string, links []link) *Snapshot {
	t.Helper()
	files := map[string]string{}
	for k, v := range s.Files {
		files[k] = string(v.Data)
	}
	for _, w := range p.Writes {
		if w.Delete {
			delete(files, w.Path)
		} else {
			files[w.Path] = string(w.Data)
		}
	}
	return parse(t, gather(tools, links, files, ""))
}

func clean(l []Iface) []Iface {
	out := slices.Clone(l)
	for i := range out {
		normalize(&out[i])
	}
	return out
}

func sameIfaces(t *testing.T, got, want []Iface) {
	t.Helper()
	g, w := clean(got), clean(want)
	slices.SortFunc(g, func(a, b Iface) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(w, func(a, b Iface) int { return strings.Compare(a.Name, b.Name) })
	if !reflect.DeepEqual(g, w) {
		gj, _ := json.MarshalIndent(g, "", " ")
		wj, _ := json.MarshalIndent(w, "", " ")
		t.Fatalf("got\n%s\nwant\n%s", gj, wj)
	}
}

func TestParseLab(t *testing.T) {
	b, err := os.ReadFile("testdata/ubuntu-lab.out")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(string(b), "192.168.220.1 54406 192.168.220.140 22")
	if err != nil {
		t.Fatal(err)
	}
	in := s.Info
	if in.OS != "Ubuntu 26.04.1 LTS" || in.Backend != Netplan || in.SSHIface != "ens37" || in.SSHAddr != "192.168.220.140" {
		t.Fatalf("%+v", in)
	}
	if len(in.Links) != 2 || in.Links[1].Kind != Ethernet || in.Links[1].Speed != 1000 || !in.Links[1].DHCP4 || !slices.Equal(in.Links[1].Addrs, []string{"192.168.220.140/24"}) || in.Links[0].Kind != Loopback {
		t.Fatalf("links %+v", in.Links)
	}
	// The file configures ens33 by an old MAC address, set-name ens33.
	sameIfaces(t, in.Ifaces, []Iface{{Name: "ens33", Kind: Ethernet, DHCP4: true, DHCP6: true}})
	if len(in.Version) != 16 {
		t.Fatalf("version %q", in.Version)
	}
}

var npTools = []string{"netplan"}

const npBase = `# servers
network:
    version: 2
    ethernets:
        eth0:
            addresses: [10.0.0.5/24]
            gateway4: 10.0.0.1
            nameservers:
                addresses: [1.1.1.1]
            routes:
                - to: 172.16.0.0/12
                  via: 10.0.0.254
                  table: 100
            optional: true # do not wait at boot
`

var npLinks = []link{{name: "lo", kind: "lo"}, {name: "eth0", mac: "00:00:00:00:00:01", addrs: []string{"10.0.0.5/24"}},
	{name: "eth1", mac: "00:00:00:00:00:02"}, {name: "eth2", mac: "00:00:00:00:00:03"}}

func TestNetplanEditOneField(t *testing.T) {
	s := parse(t, gather(npTools, npLinks, map[string]string{"/etc/netplan/50-cloud-init.yaml": npBase}, ""))
	eth0 := s.Info.Ifaces[0]
	if eth0.Gateway4 != "10.0.0.1" || !slices.Equal(eth0.Kept, []string{"1 route nâng cao"}) || s.Info.SSHIface != "eth0" {
		t.Fatalf("%+v ssh %q", eth0, s.Info.SSHIface)
	}
	want := clean(s.Info.Ifaces)
	want[0].Addrs = []string{"10.0.0.6/24"}
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	d := Diff(npBase, string(p.Writes[0].Data))
	if !strings.Contains(d, "- ") || !strings.Contains(d, "+             addresses: [10.0.0.6/24]") || strings.Count(d, "\n+") != 1 {
		t.Fatalf("diff:\n%s", d)
	}
	out := string(p.Writes[0].Data)
	for _, keep := range []string{"# servers", "gateway4: 10.0.0.1", "table: 100", "optional: true # do not wait at boot"} {
		if !strings.Contains(out, keep) {
			t.Errorf("lost %q:\n%s", keep, out)
		}
	}
	if p.Writes[0].Mode != "600" || !slices.Equal(p.Verify, []string{"netplan generate"}) || !slices.Equal(p.Post, []string{"netplan apply"}) {
		t.Fatalf("%+v", p)
	}
	if len(p.Warnings) != 2 || !strings.Contains(p.Warnings[0], "SSH") || !strings.Contains(p.Warnings[1], "cloud-init") {
		t.Fatalf("warnings %q", p.Warnings)
	}
	sameIfaces(t, reparse(t, s, p, npTools, npLinks).Info.Ifaces, want)

	// The gateway moves to routes; the route it does not edit stays.
	want[0].Gateway4 = "10.0.0.2"
	p, err = s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	out = string(p.Writes[0].Data)
	if strings.Contains(out, "gateway4") || !strings.Contains(out, "table: 100") || !strings.Contains(out, "to: default") {
		t.Fatalf("%s", out)
	}
	sameIfaces(t, reparse(t, s, p, npTools, npLinks).Info.Ifaces, want)

	if _, err := s.Plan(clean(s.Info.Ifaces)); err != ErrNoChange {
		t.Fatalf("no change: %v", err)
	}
}

func TestNetplanBondVLANBridge(t *testing.T) {
	s := parse(t, gather(npTools, npLinks, map[string]string{"/etc/netplan/50-cloud-init.yaml": npBase}, ""))
	want := append(clean(s.Info.Ifaces),
		Iface{Name: "bond0", Kind: Bond, Members: []string{"eth1", "eth2"}, BondMode: "802.3ad", BondMiimon: 100, BondLACP: "fast", BondHash: "layer3+4", MTU: 9000},
		Iface{Name: "bond0.20", Kind: VLAN, VLANLink: "bond0", VLANID: 20, Addrs: []string{"10.20.0.5/24", "fd00:20::5/64"}, Gateway6: "fd00:20::1", DHCP4: false},
		Iface{Name: "br0", Kind: Bridge, Members: nil, DHCP4: true, STP: false, Routes: []Route{{To: "192.168.50.0/24", Via: "10.0.0.250", Metric: 50}}},
	)
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Warnings) != 1 { // only cloud-init: eth0 is untouched
		t.Fatalf("warnings %q", p.Warnings)
	}
	got := reparse(t, s, p, npTools, npLinks)
	// netplan needs the members defined: they come back as bare ethernets.
	sameIfaces(t, got.Info.Ifaces, append(want, Iface{Name: "eth1", Kind: Ethernet}, Iface{Name: "eth2", Kind: Ethernet}))

	// Delete the bridge and the VLAN; netplan apply leaves the devices.
	want2 := clean(got.Info.Ifaces)
	want2 = slices.DeleteFunc(want2, func(f Iface) bool { return f.Name == "br0" || f.Name == "bond0.20" })
	p, err = got.Plan(want2)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Post, []string{"ip link delete bond0.20 2>/dev/null || true", "ip link delete br0 2>/dev/null || true", "netplan apply"}) {
		t.Fatalf("post %q", p.Post)
	}
	sameIfaces(t, reparse(t, got, p, npTools, npLinks).Info.Ifaces, want2)

	// An ethernet is not deleted, only left without addresses.
	if _, err := got.Plan(clean(got.Info.Ifaces)[1:]); err == nil || !strings.Contains(err.Error(), "chỉ xoá được") {
		t.Fatalf("delete eth0: %v", err)
	}
}

func TestNetplanVLANNeedsManagedLink(t *testing.T) {
	s := parse(t, gather(npTools, npLinks, map[string]string{"/etc/netplan/50-cloud-init.yaml": npBase}, ""))
	want := append(clean(s.Info.Ifaces), Iface{Name: "eth1.5", Kind: VLAN, VLANLink: "eth1", VLANID: 5})
	if _, err := s.Plan(want); err == nil || !strings.Contains(err.Error(), "chưa được netplan quản lý") {
		t.Fatal(err)
	}
}

// The installer's file, with the empty sections it may carry.
const npSubiquity = `# This is the network config written by 'subiquity'
network:
  ethernets:
    ens33:
      dhcp4: false
      addresses:
        - 192.168.234.20/24
      routes:
        - to: default
          via: 192.168.234.2
    ens37:
      dhcp4: false
    ens38:
      dhcp4: false
  bonds: {}
  version: 2
  vlans: {}
`

var subLinks = []link{{name: "lo", kind: "lo"}, {name: "ens33", addrs: []string{"192.168.234.20/24"}}, {name: "ens37"}, {name: "ens38"}}

const npBondBlock = `  bonds:
    bond0:
      addresses:
        - 10.10.0.100/24
      routes:
        - to: default
          via: 10.10.0.1
      nameservers:
        addresses:
          - 1.1.1.1
      interfaces:
        - ens37
        - ens38
      parameters:
`

func TestNetplanBondWrittenInBlockStyle(t *testing.T) {
	s := parse(t, gather(npTools, subLinks, map[string]string{"/etc/netplan/00-installer-config.yaml": npSubiquity}, ""))
	bond := Iface{Name: "bond0", Kind: Bond, Members: []string{"ens37", "ens38"}, BondMode: "802.3ad", BondMiimon: 100, BondHash: "layer2+3",
		Addrs: []string{"10.10.0.100/24"}, Gateway4: "10.10.0.1", DNS: []string{"1.1.1.1"}}
	p, err := s.Plan(append(clean(s.Info.Ifaces), bond))
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(npSubiquity, "  bonds: {}")
	want := head + npBondBlock + "        mode: 802.3ad\n        mii-monitor-interval: 100\n        transmit-hash-policy: layer2+3\n  version: 2\n"
	if got := string(p.Writes[0].Data); got != want {
		t.Fatalf("got\n%s\nwant\n%s\ndiff\n%s", got, want, Diff(want, got))
	}
	sameIfaces(t, reparse(t, s, p, npTools, subLinks).Info.Ifaces, append(clean(s.Info.Ifaces), bond))
}

func TestNetplanBondModeChange(t *testing.T) {
	// A bond written on one line, with options for 802.3ad only.
	file := strings.Replace(npSubiquity, "  bonds: {}\n", "  bonds: {bond0: {addresses: [10.10.0.100/24], routes: [{to: default, via: 10.10.0.1}], nameservers: {addresses: [1.1.1.1]}, "+
		"interfaces: [ens37, ens38], parameters: {mode: 802.3ad, mii-monitor-interval: 100, transmit-hash-policy: layer2+3, lacp-rate: fast, ad-select: stable, min-links: 1}}}\n", 1)
	s := parse(t, gather(npTools, subLinks, map[string]string{"/etc/netplan/00-installer-config.yaml": file}, ""))
	have := find(s.Info.Ifaces, "bond0")
	if have == nil || have.BondLACP != "fast" || have.BondMinLinks != 1 || !slices.Equal(have.Kept, []string{"parameters: ad-select"}) {
		t.Fatalf("bond0 %+v", have)
	}
	// Only the mode changes; what active-backup does not use goes with it,
	// even though the request still carries it.
	want := clean(s.Info.Ifaces)
	b := find(want, "bond0")
	b.BondMode, b.BondLACP, b.BondHash, b.BondMinLinks = "active-backup", "fast", "layer2+3", 1
	b.BondPrimary, b.BondFailMAC, b.BondUpDelay = "ens37", "active", 200
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(npSubiquity, "  bonds: {}")
	exp := head + npBondBlock + "        mode: active-backup\n        mii-monitor-interval: 100\n        primary: ens37\n        up-delay: 200\n        fail-over-mac-policy: active\n  version: 2\n"
	if got := string(p.Writes[0].Data); got != exp {
		t.Fatalf("got\n%s\nwant\n%s\ndiff\n%s", got, exp, Diff(exp, got))
	}
	// networkd would keep the bond it has: it is made anew.
	if !slices.Equal(p.Post, []string{"ip link delete bond0 2>/dev/null || true", "netplan apply"}) {
		t.Fatalf("post %q", p.Post)
	}
	got := find(reparse(t, s, p, npTools, subLinks).Info.Ifaces, "bond0")
	if got.BondMode != "active-backup" || got.BondHash != "" || got.BondLACP != "" || got.BondMinLinks != 0 || got.BondPrimary != "ens37" ||
		got.BondFailMAC != "active" || got.BondUpDelay != 200 || len(got.Kept) != 0 {
		t.Fatalf("after %+v", got)
	}

	// Taking a member out lets go of it without making the bond anew.
	want = clean(s.Info.Ifaces)
	find(want, "bond0").Members = []string{"ens37"}
	find(want, "bond0").BondMinLinks = 1
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Post, []string{"ip link set dev ens38 nomaster 2>/dev/null || true", "netplan apply"}) {
		t.Fatalf("post %q", p.Post)
	}

	// A bond left as it was is not rewritten for options its mode ignores.
	want = clean(s.Info.Ifaces)
	find(want, "ens33").MTU = 1400
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if out := string(p.Writes[0].Data); !strings.Contains(out, "mtu: 1400") || !strings.Contains(out, "ad-select: stable") {
		t.Fatalf("%s", out)
	}
}

func TestNetplanShutdown(t *testing.T) {
	s := parse(t, gather(npTools, subLinks, map[string]string{"/etc/netplan/00-installer-config.yaml": npSubiquity}, ""))
	want := clean(s.Info.Ifaces)
	find(want, "ens38").Down = true
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if out := string(p.Writes[0].Data); !strings.Contains(out, "    ens38:\n      dhcp4: false\n      activation-mode: \"off\"\n") {
		t.Fatalf("%s", out)
	}
	if !slices.Equal(p.Post, []string{"netplan apply", "ip link set dev ens38 down 2>/dev/null || true"}) {
		t.Fatalf("post %q", p.Post)
	}
	down := reparse(t, s, p, npTools, subLinks)
	if !find(down.Info.Ifaces, "ens38").Down {
		t.Fatalf("not read back as down: %+v", down.Info.Ifaces)
	}

	// And up again.
	want = clean(down.Info.Ifaces)
	find(want, "ens38").Down = false
	if p, err = down.Plan(want); err != nil {
		t.Fatal(err)
	}
	if out := string(p.Writes[0].Data); strings.Contains(out, "activation-mode") {
		t.Fatalf("%s", out)
	}
	if !slices.Equal(p.Post, []string{"netplan apply", "ip link set dev ens38 up 2>/dev/null || true"}) {
		t.Fatalf("post %q", p.Post)
	}

	// A member is shut down with its bond, not on its own.
	want = append(clean(s.Info.Ifaces), Iface{Name: "bond0", Kind: Bond, BondMode: "active-backup", Members: []string{"ens37", "ens38"}})
	find(want, "ens37").Down = true
	if _, err := s.Plan(want); err == nil || !strings.Contains(err.Error(), "không tắt riêng") {
		t.Fatalf("member down: %v", err)
	}

	// Shutting the SSH card says the connection goes with it.
	s = parse(t, gather(npTools, npLinks, map[string]string{"/etc/netplan/50-cloud-init.yaml": npBase}, ""))
	want = clean(s.Info.Ifaces)
	want[0].Down = true
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(p.Warnings[0], "tắt eth0") {
		t.Fatalf("warnings %q", p.Warnings)
	}
}

func TestNetplanMergedFiles(t *testing.T) {
	files := map[string]string{
		"/etc/netplan/01-a.yaml": "network:\n  version: 2\n  ethernets:\n    eth0:\n      dhcp4: true\n      mtu: 1400\n",
		"/etc/netplan/90-b.yaml": "network:\n  ethernets:\n    eth0:\n      dhcp4: false\n      addresses: [10.0.0.5/24]\n",
	}
	s := parse(t, gather(npTools, npLinks, files, ""))
	sameIfaces(t, s.Info.Ifaces, []Iface{{Name: "eth0", Kind: Ethernet, Addrs: []string{"10.0.0.5/24"}, MTU: 1400}})
	want := clean(s.Info.Ifaces)
	want[0].Addrs, want[0].DHCP4 = nil, true
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Writes) != 2 {
		t.Fatalf("writes %d", len(p.Writes))
	}
	if b := string(p.Writes[1].Data); strings.Contains(b, "dhcp4") || strings.Contains(b, "addresses") {
		t.Fatalf("90-b keeps overriding:\n%s", b)
	}
	sameIfaces(t, reparse(t, s, p, npTools, npLinks).Info.Ifaces, want)
}

func TestNetplanNewFile(t *testing.T) {
	s := parse(t, gather(npTools, npLinks, nil, ""))
	if s.Info.Backend != Netplan {
		t.Fatal(s.Info.Backend)
	}
	want := []Iface{{Name: "eth1", Kind: Ethernet, DHCP4: true}}
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if p.Writes[0].Path != npNewFile || p.Writes[0].Old != nil {
		t.Fatalf("%+v", p.Writes[0])
	}
	sameIfaces(t, reparse(t, s, p, npTools, npLinks).Info.Ifaces, want)
}

var eniTools = []string{"ifup", "ifquery"}

const eniDebian = `# This file describes the network interfaces available on your system
source /etc/network/interfaces.d/*

# The loopback network interface
auto lo
iface lo inet loopback

# The primary network interface
allow-hotplug ens18
iface ens18 inet static
	address 10.0.0.5
	netmask 255.255.255.0
	gateway 10.0.0.1
	# dns-* options are implemented by the resolvconf package
	dns-nameservers 1.1.1.1 8.8.8.8
	hwaddress ether 00:11:22:33:44:55
	up ip route add 192.168.9.0/24 via 10.0.0.254 metric 5
	down ip route del 192.168.9.0/24 via 10.0.0.254 || true
iface ens18 inet6 auto
`

var eniLinks = []link{{name: "lo", kind: "lo"}, {name: "ens18", addrs: []string{"10.0.0.5/24"}}, {name: "ens19"}, {name: "ens20"}}

func TestENIClassic(t *testing.T) {
	files := map[string]string{eniMain: eniDebian}
	s := parse(t, gather(eniTools, eniLinks, files, ""))
	if s.Info.Backend != IfUpDown || s.Info.BackendName != "ifupdown" {
		t.Fatal(s.Info.Backend, s.Info.BackendName)
	}
	sameIfaces(t, s.Info.Ifaces, []Iface{{Name: "ens18", Kind: Ethernet, Addrs: []string{"10.0.0.5/24"}, Gateway4: "10.0.0.1", DHCP6: true,
		DNS: []string{"1.1.1.1", "8.8.8.8"}, Routes: []Route{{To: "192.168.9.0/24", Via: "10.0.0.254", Metric: 5}}}})
	if !slices.Equal(s.Info.Ifaces[0].Kept, []string{"hwaddress"}) {
		t.Fatalf("kept %q", s.Info.Ifaces[0].Kept)
	}

	want := clean(s.Info.Ifaces)
	want[0].Gateway4 = "10.0.0.2"
	want = append(want, Iface{Name: "ens19.100", Kind: VLAN, VLANLink: "ens19", VLANID: 100, Addrs: []string{"10.100.0.5/24"}})
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	out := string(p.Writes[0].Data)
	for _, keep := range []string{"source /etc/network/interfaces.d/*", "allow-hotplug ens18", "\thwaddress ether 00:11:22:33:44:55", "# dns-* options", "iface lo inet loopback",
		"\tgateway 10.0.0.2", "\taddress 10.0.0.5/24", "auto ens19.100\niface ens19.100 inet static\n\taddress 10.100.0.5/24\n\tvlan-raw-device ens19\n"} {
		if !strings.Contains(out, keep) {
			t.Errorf("missing %q:\n%s", keep, out)
		}
	}
	if strings.Contains(out, "auto ens18") || strings.Contains(out, "netmask") {
		t.Errorf("allow-hotplug was enough; netmask folded into the address:\n%s", out)
	}
	if !slices.Equal(p.Pre, []string{"ifdown ens18 2>/dev/null || true"}) || !slices.Equal(p.Post, []string{"ifup ens18", "ifup ens19.100"}) ||
		!slices.Equal(p.Verify, []string{"ifquery -a >/dev/null"}) || !slices.Equal(p.Undo, []string{"ifup ens18 2>/dev/null || true"}) {
		t.Fatalf("pre %q post %q undo %q", p.Pre, p.Post, p.Undo)
	}
	sameIfaces(t, reparse(t, s, p, eniTools, eniLinks).Info.Ifaces, want)

	bad := clean(s.Info.Ifaces)
	bad[0].Addrs = append(bad[0].Addrs, "10.0.0.6/24")
	if _, err := s.Plan(bad); err == nil || !strings.Contains(err.Error(), "một địa chỉ") {
		t.Fatal(err)
	}
}

const eniProxmox = `auto lo
iface lo inet loopback

iface eno1 inet manual

iface eno2 inet manual

auto bond0
iface bond0 inet manual
	bond-slaves eno1 eno2
	bond-miimon 100
	bond-mode 802.3ad
	bond-xmit-hash-policy layer2+3

auto vmbr0
iface vmbr0 inet static
	address 10.0.0.2/24
	gateway 10.0.0.1
	bridge-ports bond0
	bridge-stp off
	bridge-fd 0

source /etc/network/interfaces.d/*
`

func TestENIProxmox(t *testing.T) {
	links := []link{{name: "lo", kind: "lo"}, {name: "eno1", master: "bond0"}, {name: "eno2", master: "bond0"}, {name: "eno3"},
		{name: "bond0", kind: "bond", master: "vmbr0"}, {name: "vmbr0", kind: "bridge", addrs: []string{"10.0.0.2/24"}}}
	tools := []string{"ifup", "ifreload", "ifquery"}
	s := parse(t, gather(tools, links, map[string]string{eniMain: eniProxmox, "/etc/network/interfaces.d/sdn": "#version:1\n"}, ""))
	if s.Info.BackendName != "ifupdown2" {
		t.Fatal(s.Info.BackendName)
	}
	sameIfaces(t, s.Info.Ifaces, []Iface{
		{Name: "eno1", Kind: Ethernet}, {Name: "eno2", Kind: Ethernet},
		{Name: "bond0", Kind: Bond, Members: []string{"eno1", "eno2"}, BondMode: "802.3ad", BondMiimon: 100, BondHash: "layer2+3"},
		{Name: "vmbr0", Kind: Bridge, Members: []string{"bond0"}, Addrs: []string{"10.0.0.2/24"}, Gateway4: "10.0.0.1"},
	})
	want := clean(s.Info.Ifaces)
	want[2].Members = []string{"eno1", "eno2", "eno3"}
	want[3].Addrs = []string{"10.0.0.3/24", "10.0.0.4/24"} // ifupdown2 takes several
	want = append(want, Iface{Name: "vmbr0.50", Kind: VLAN, VLANLink: "vmbr0", VLANID: 50})
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Post, []string{"ifreload -a"}) || len(p.Pre) != 0 {
		t.Fatalf("%+v", p)
	}
	out := string(p.Writes[0].Data)
	for _, keep := range []string{"\tbridge-fd 0", "iface eno3 inet manual", "\tbond-slaves eno1 eno2 eno3", "\tvlan-id 50", "source /etc/network/interfaces.d/*"} {
		if !strings.Contains(out, keep) {
			t.Errorf("missing %q:\n%s", keep, out)
		}
	}
	sameIfaces(t, reparse(t, s, p, tools, links).Info.Ifaces, append(want, Iface{Name: "eno3", Kind: Ethernet}))
}

const nmOut = `@conn 11111111-1111-1111-1111-111111111111
connection.id:Wired connection 1
connection.uuid:11111111-1111-1111-1111-111111111111
connection.type:802-3-ethernet
connection.interface-name:ens192
connection.master:
connection.slave-type:
802-3-ethernet.mtu:auto
ipv4.method:manual
ipv4.dns:8.8.8.8
ipv4.dns-search:corp.local
ipv4.addresses:192.168.10.5/24
ipv4.gateway:192.168.10.1
ipv4.routes:10.50.0.0/16 192.168.10.254 20
ipv6.method:auto
ipv6.addresses:
ipv6.gateway:--
GENERAL.DEVICES:ens192
@conn 22222222-2222-2222-2222-222222222222
connection.id:bond0
connection.uuid:22222222-2222-2222-2222-222222222222
connection.type:bond
connection.interface-name:bond0
ipv4.method:manual
ipv4.addresses:10.1.0.5/24
ipv6.method:disabled
ipv6.addresses:fd00\:1\:\:5/64
bond.options:mode=802.3ad,miimon=100,updelay=200
GENERAL.DEVICES:bond0
@conn 33333333-3333-3333-3333-333333333333
connection.id:bond0-port1
connection.type:802-3-ethernet
connection.interface-name:ens224
connection.master:bond0
connection.slave-type:bond
@conn 44444444-4444-4444-4444-444444444444
connection.id:bond0-port2
connection.type:802-3-ethernet
connection.interface-name:ens256
connection.master:22222222-2222-2222-2222-222222222222
connection.slave-type:bond
@conn 55555555-5555-5555-5555-555555555555
connection.id:ens161
connection.type:802-3-ethernet
connection.interface-name:ens161
ipv4.method:auto
ipv6.method:ignore
`

func TestNM(t *testing.T) {
	links := []link{{name: "ens192", addrs: []string{"10.0.0.5/24"}}, {name: "ens224", master: "bond0"}, {name: "ens256", master: "bond0"},
		{name: "ens161"}, {name: "bond0", kind: "bond"}}
	tools := []string{"nmcli", "nm-active"}
	s := parse(t, gather(tools, links, nil, nmOut))
	if s.Info.Backend != NM {
		t.Fatal(s.Info.Backend)
	}
	sameIfaces(t, s.Info.Ifaces, []Iface{
		{Name: "ens192", Kind: Ethernet, Addrs: []string{"192.168.10.5/24"}, Gateway4: "192.168.10.1", DHCP6: true, DNS: []string{"8.8.8.8"},
			Search: []string{"corp.local"}, Routes: []Route{{To: "10.50.0.0/16", Via: "192.168.10.254", Metric: 20}}},
		{Name: "bond0", Kind: Bond, Addrs: []string{"10.1.0.5/24"}, Members: []string{"ens224", "ens256"}, BondMode: "802.3ad", BondMiimon: 100, BondUpDelay: 200},
		{Name: "ens161", Kind: Ethernet, DHCP4: true},
	})

	want := clean(s.Info.Ifaces)
	want[0].Addrs = []string{"192.168.10.6/24"}
	want[1].BondMiimon = 200
	want[1].Members = []string{"ens224", "ens161"} // ens161 drops its own DHCP to join
	want = slices.DeleteFunc(want, func(f Iface) bool { return f.Name == "ens161" })
	want = append(want, Iface{Name: "bond0.30", Kind: VLAN, VLANLink: "bond0", VLANID: 30, DHCP4: true})
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	wantCmds := []string{
		"nmcli connection delete 44444444-4444-4444-4444-444444444444",
		"nmcli connection delete 55555555-5555-5555-5555-555555555555",
		"nmcli connection modify 11111111-1111-1111-1111-111111111111 ipv4.addresses 192.168.10.6/24",
		"nmcli connection modify 22222222-2222-2222-2222-222222222222 bond.options mode=802.3ad,miimon=200,updelay=200",
		"nmcli connection add type ethernet con-name bond0-port-ens161 ifname ens161 master bond0 slave-type bond",
		"nmcli connection add type vlan con-name bond0.30 ifname bond0.30 ipv4.method auto ipv6.method disabled vlan.id 30 vlan.parent bond0",
		"nmcli connection up 11111111-1111-1111-1111-111111111111",
		"nmcli connection up 22222222-2222-2222-2222-222222222222",
		"nmcli connection up bond0.30",
		"nmcli connection up bond0-port-ens161",
	}
	if !slices.Equal(p.Post, wantCmds) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(p.Post, "\n"), strings.Join(wantCmds, "\n"))
	}
}

func TestNMBondModeAndShutdown(t *testing.T) {
	out := strings.Replace(nmOut, "bond.options:mode=802.3ad,miimon=100,updelay=200", "bond.options:mode=802.3ad,ad_select=bandwidth,lacp_rate=fast,miimon=100,xmit_hash_policy=layer3+4", 1)
	links := []link{{name: "ens192", addrs: []string{"10.0.0.5/24"}}, {name: "ens224", master: "bond0"}, {name: "ens256", master: "bond0"},
		{name: "ens161"}, {name: "bond0", kind: "bond"}}
	tools := []string{"nmcli", "nm-active"}
	s := parse(t, gather(tools, links, nil, out))
	b := find(s.Info.Ifaces, "bond0")
	if b.BondLACP != "fast" || b.BondHash != "layer3+4" || !slices.Equal(b.Kept, []string{"bond: ad_select"}) {
		t.Fatalf("bond0 %+v", b)
	}

	// To active-backup: the 802.3ad options go, the new ones come.
	want := clean(s.Info.Ifaces)
	b = find(want, "bond0")
	b.BondMode, b.BondPrimary, b.BondFailMAC = "active-backup", "ens224", "active"
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	wantCmds := []string{
		"nmcli connection modify 22222222-2222-2222-2222-222222222222 bond.options mode=active-backup,fail_over_mac=active,miimon=100,primary=ens224",
		"nmcli connection up 22222222-2222-2222-2222-222222222222",
	}
	if !slices.Equal(p.Post, wantCmds) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(p.Post, "\n"), strings.Join(wantCmds, "\n"))
	}

	// Shutting the bond down keeps its ports from bringing it back.
	want = clean(s.Info.Ifaces)
	find(want, "bond0").Down = true
	find(want, "ens161").Down = true
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	wantCmds = []string{
		"nmcli connection modify 55555555-5555-5555-5555-555555555555 connection.autoconnect no",
		"nmcli connection modify 22222222-2222-2222-2222-222222222222 connection.autoconnect no",
		"nmcli connection modify 33333333-3333-3333-3333-333333333333 connection.autoconnect no",
		"nmcli connection modify 44444444-4444-4444-4444-444444444444 connection.autoconnect no",
		"nmcli device disconnect ens161 2>/dev/null || true",
		"nmcli device disconnect bond0 2>/dev/null || true",
	}
	if !slices.Equal(p.Post, wantCmds) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(p.Post, "\n"), strings.Join(wantCmds, "\n"))
	}

	// Read back as down, and brought up again with its ports.
	down := strings.NewReplacer("connection.id:bond0\n", "connection.id:bond0\nconnection.autoconnect:no\n",
		"connection.id:bond0-port1\n", "connection.id:bond0-port1\nconnection.autoconnect:no\n").Replace(out)
	s = parse(t, gather(tools, links, nil, down))
	if !find(s.Info.Ifaces, "bond0").Down {
		t.Fatalf("%+v", s.Info.Ifaces)
	}
	want = clean(s.Info.Ifaces)
	find(want, "bond0").Down = false
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	wantCmds = []string{
		"nmcli connection modify 22222222-2222-2222-2222-222222222222 connection.autoconnect yes",
		"nmcli connection modify 33333333-3333-3333-3333-333333333333 connection.autoconnect yes",
		"nmcli connection modify 44444444-4444-4444-4444-444444444444 connection.autoconnect yes",
		"nmcli connection up 22222222-2222-2222-2222-222222222222",
		"nmcli connection up 33333333-3333-3333-3333-333333333333",
		"nmcli connection up 44444444-4444-4444-4444-444444444444",
	}
	if !slices.Equal(p.Post, wantCmds) {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(p.Post, "\n"), strings.Join(wantCmds, "\n"))
	}
}

const eniBond = `auto lo
iface lo inet loopback

allow-hotplug ens18
iface ens18 inet dhcp

auto bond0
iface bond0 inet static
	address 10.1.0.5/24
	bond-slaves ens19 ens20
	bond-mode 802.3ad
	bond-miimon 100
	bond-lacp-rate fast
	bond-xmit-hash-policy layer3+4
	bond-ad-select bandwidth
`

func TestENIBondModeAndShutdown(t *testing.T) {
	s := parse(t, gather(eniTools, eniLinks, map[string]string{eniMain: eniBond}, ""))
	want := clean(s.Info.Ifaces)
	b := find(want, "bond0")
	b.BondMode, b.BondPrimary, b.BondUpDelay = "active-backup", "ens19", 200
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	out := string(p.Writes[0].Data)
	if !strings.Contains(out, "\tbond-mode active-backup\n\tbond-miimon 100\n\tbond-primary ens19\n\tbond-updelay 200\n") ||
		strings.Contains(out, "lacp") || strings.Contains(out, "xmit") || strings.Contains(out, "ad-select") {
		t.Fatalf("%s", out)
	}
	if !slices.Equal(p.Pre, []string{"ifdown bond0 2>/dev/null || true"}) || !slices.Equal(p.Post, []string{"ifup bond0"}) {
		t.Fatalf("pre %q post %q", p.Pre, p.Post)
	}

	// Shut down: no "allow-hotplug" any more, taken down, not up again.
	want = clean(s.Info.Ifaces)
	find(want, "ens18").Down = true
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if out := string(p.Writes[0].Data); strings.Contains(out, "allow-hotplug") || !strings.Contains(out, "iface ens18 inet dhcp") {
		t.Fatalf("%s", out)
	}
	if !slices.Equal(p.Post, []string{"ifdown ens18 2>/dev/null || true", "ip link set dev ens18 down 2>/dev/null || true"}) {
		t.Fatalf("post %q", p.Post)
	}
	down := reparse(t, s, p, eniTools, eniLinks)
	if !find(down.Info.Ifaces, "ens18").Down || find(down.Info.Ifaces, "bond0").Down {
		t.Fatalf("%+v", down.Info.Ifaces)
	}
	want = clean(down.Info.Ifaces)
	find(want, "ens18").Down = false
	if p, err = down.Plan(want); err != nil {
		t.Fatal(err)
	}
	if out := string(p.Writes[0].Data); !strings.Contains(out, "auto ens18\niface ens18 inet dhcp") {
		t.Fatalf("%s", out)
	}
	if !slices.Equal(p.Post, []string{"ifup ens18"}) {
		t.Fatalf("post %q", p.Post)
	}

	// ifupdown2 makes a bond anew for its mode; a bridge changes in place.
	tools := []string{"ifup", "ifreload", "ifquery"}
	links := []link{{name: "lo", kind: "lo"}, {name: "eno1", master: "bond0"}, {name: "eno2", master: "bond0"},
		{name: "bond0", kind: "bond", master: "vmbr0"}, {name: "vmbr0", kind: "bridge", addrs: []string{"10.0.0.2/24"}}}
	s = parse(t, gather(tools, links, map[string]string{eniMain: eniProxmox}, ""))
	want = clean(s.Info.Ifaces)
	find(want, "bond0").BondMode = "balance-alb"
	find(want, "vmbr0").STP = true
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Post, []string{"ip link delete bond0 2>/dev/null || true", "ifreload -a"}) {
		t.Fatalf("post %q", p.Post)
	}
	if out := string(p.Writes[0].Data); strings.Contains(out, "xmit") || !strings.Contains(out, "bond-mode balance-alb") {
		t.Fatalf("%s", out)
	}
}

func TestCheck(t *testing.T) {
	links := []Link{{Name: "eth0", Kind: Ethernet}, {Name: "eth1", Kind: Ethernet}, {Name: "wlan0", Kind: Wifi}}
	for _, c := range []struct {
		want []Iface
		err  string
	}{
		{[]Iface{{Name: "eth0", Kind: Ethernet, Addrs: []string{"10.0.0.5"}}}, "IP/prefix"},
		{[]Iface{{Name: "eth0", Kind: Ethernet, DHCP4: true, Addrs: []string{"10.0.0.5/24"}}}, "DHCP"},
		{[]Iface{{Name: "eth0", Kind: Ethernet, Gateway4: "10.0.0.1"}}, "IPv4 tĩnh"},
		{[]Iface{{Name: "v", Kind: VLAN, VLANLink: "eth0", VLANID: 4095}}, "4094"},
		{[]Iface{{Name: "v", Kind: VLAN, VLANLink: "eth9", VLANID: 5}}, "không có"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "802.3ad", Members: []string{"eth0"}}, {Name: "eth0", Kind: Ethernet, DHCP4: true}}, "IP riêng"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "802.3ad", Members: []string{"wlan0"}}}, "vật lý"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "x"}}, "chế độ"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup", BondLACP: "fast"}}, "802.3ad"},
		{[]Iface{{Name: "b1", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}}, {Name: "b2", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}}}, "đang là thành viên"},
		{[]Iface{{Name: "a-very-long-name0", Kind: Ethernet}}, "15"},
		{[]Iface{{Name: "eth0", Kind: Ethernet, DNS: []string{"dns.google"}}}, "DNS"},
		{[]Iface{{Name: "eth0", Kind: Ethernet, Addrs: []string{"10.0.0.5/24"}, Routes: []Route{{To: "0.0.0.0/0", Via: "10.0.0.1"}}}}, "gateway"},
		{[]Iface{{Name: "eth0", Kind: Ethernet, MTU: 20}}, "MTU"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup"}}, "ít nhất một"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "802.3ad", Members: []string{"eth0"}, BondMinLinks: 2}}, "min links"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}, BondUpDelay: 200}}, "MII monitor"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}, BondMiimon: 100, BondDownDelay: 150}}, "bội số"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}, BondFailMAC: "x"}}, "fail_over_mac"},
		{[]Iface{{Name: "b", Kind: Bond, BondMode: "active-backup", Members: []string{"eth0"}}, {Name: "eth0", Kind: Ethernet, Down: true}}, "không tắt riêng"},
	} {
		err := Check(c.want, links, nil)
		if err == nil || !strings.Contains(err.Error(), c.err) {
			t.Errorf("%+v: %v, want %q", c.want, err, c.err)
		}
	}
	ok := []Iface{{Name: "br0", Kind: Bridge, Members: []string{"b"}, DHCP4: true}, {Name: "b", Kind: Bond, BondMode: "802.3ad", BondLACP: "fast", Members: []string{"eth0", "eth1"}}}
	if err := Check(ok, links, nil); err != nil {
		t.Fatal(err)
	}
}

func TestScript(t *testing.T) {
	p := &Plan{
		Writes: []Write{{Path: "/etc/a b", Data: []byte("new\n"), Old: []byte("old\n")}, {Path: "/etc/c", Data: []byte("c\n"), Mode: "600"}},
		Pre:    []string{"ifdown x || true"}, Verify: []string{"check"}, Undo: []string{"ifup x"}, Post: []string{"apply"},
	}
	s := p.Script()
	for _, want := range []string{"mktemp -d /tmp/netcfg.XXXXXXXX", base64.StdEncoding.EncodeToString([]byte("new\n")), "setsid sh", `rm -rf "$d"`} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	run := p.runScript()
	for _, want := range []string{"cat \"$d/o0\" > '/etc/a b'", "rm -f /etc/c", "ifup x", "chmod 600 /etc/c", "check || { restore; fail", "apply || fail", "echo " + MarkOK} {
		if !strings.Contains(run, want) {
			t.Errorf("run.sh lacks %q:\n%s", want, run)
		}
	}
	if Outcome("x\nNETCFG-OK\n") != nil || Outcome("boom\nNETCFG-ERR lệnh lỗi: apply\n") == nil || Outcome("") == nil {
		t.Fatal("outcome")
	}
	if pv := p.Preview(); !strings.Contains(pv, "Sửa file /etc/a b\n- old\n+ new") || !strings.Contains(pv, "Tạo file /etc/c") {
		t.Fatalf("preview:\n%s", pv)
	}
}

func TestDiff(t *testing.T) {
	a := "1\n2\n3\n4\n5\n6\n7\n8\n"
	b := "1\n2\n3\n4\nX\n6\n7\n8\n"
	if d := Diff(a, b); d != "  ...\n  3\n  4\n- 5\n+ X\n  6\n  7\n  ...\n" && d != "  3\n  4\n- 5\n+ X\n  6\n  7\n" {
		t.Fatalf("%q", d)
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{"eth0": "eth0", "a b": "'a b'", "it's": `'it'\''s'`, "": "''", "mode=802.3ad,miimon=100": "mode=802.3ad,miimon=100"} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %q, want %q", in, got, want)
		}
	}
}

// Without "ip -j": what GatherScript printed in an Alpine (BusyBox ip) and
// a CentOS 7 container with dummy0 (10.9.0.5/24, fd00:9::5/64), dummy1 in
// bond0, VLAN dummy0.20 (10.20.0.5/24) and br0.
func TestParseWithoutJSON(t *testing.T) {
	for _, c := range []struct {
		file, os, dummy string
		dummyKind       Kind
	}{
		{"testdata/alpine-busybox.txt", "Alpine Linux v3.20", "", Other}, // BusyBox ip has no -d: a dummy is just virtual
		{"testdata/centos7.txt", "CentOS Linux 7 (Core)", "dummy (card ảo)", Ethernet},
	} {
		b, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatal(err)
		}
		s, err := Parse(string(b), "172.17.0.1 40000 172.17.0.2 22")
		if err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
		if s.Info.OS != c.os || s.Info.SSHIface != "eth0" {
			t.Fatalf("%s: %+v", c.file, s.Info)
		}
		got := map[string]Link{}
		for _, l := range s.Info.Links {
			got[l.Name] = l
		}
		if len(got) != 7 {
			t.Fatalf("%s: %+v", c.file, s.Info.Links)
		}
		d0, v, bond, br, lo, eth0 := got["dummy0"], got["dummy0.20"], got["bond0"], got["br0"], got["lo"], got["eth0"]
		if d0.Kind != c.dummyKind || d0.Detail != c.dummy || d0.MTU != 1500 || !d0.Carrier || d0.State != "unknown" ||
			!slices.Equal(d0.Addrs, []string{"10.9.0.5/24", "fd00:9::5/64"}) || d0.MAC == "" {
			t.Errorf("%s: dummy0 %+v", c.file, d0)
		}
		if v.Kind != VLAN || v.VLANID != 20 || v.VLANLink != "dummy0" || !slices.Equal(v.Addrs, []string{"10.20.0.5/24"}) {
			t.Errorf("%s: vlan %+v", c.file, v)
		}
		if bond.Kind != Bond || bond.Detail == "" || got["dummy1"].Master != "bond0" || br.Kind != Bridge || lo.Kind != Loopback {
			t.Errorf("%s: bond %+v br %+v lo %+v dummy1 %+v", c.file, bond, br, lo, got["dummy1"])
		}
		if eth0.Kind != Other || eth0.Speed != 10000 || !slices.Equal(eth0.Addrs, []string{"172.17.0.2/16"}) {
			t.Errorf("%s: eth0 %+v", c.file, eth0)
		}
	}
}

func TestTextAddrs(t *testing.T) {
	as := textAddrs([]string{
		`2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP qlen 1000\    link/ether 02:42:ac:11:00:02 brd ff:ff:ff:ff:ff:ff`,
		`2: eth0    inet 10.0.0.5/24 brd 10.0.0.255 scope global dynamic eth0\       valid_lft 86000sec preferred_lft 86000sec`,
		`2: eth0    inet6 2001:db8::5/64 scope global dynamic mngtmpaddr \       valid_lft 86000sec preferred_lft 14000sec`,
		`3: ppp0    inet 10.64.0.1 peer 10.64.0.2/32 scope global ppp0\       valid_lft forever preferred_lft forever`,
	})
	want := []ipAddr{
		{Name: "eth0", Addrs: []ipAddrInfo{{Family: "inet", Local: "10.0.0.5", Prefix: 24, Scope: "global", Dynamic: true}, {Family: "inet6", Local: "2001:db8::5", Prefix: 64, Scope: "global", Dynamic: true}}},
		{Name: "ppp0", Addrs: []ipAddrInfo{{Family: "inet", Local: "10.64.0.1", Prefix: 32, Scope: "global"}}},
	}
	if !reflect.DeepEqual(as, want) {
		t.Fatalf("%+v", as)
	}
	d, ok := parseIPDetail(`4: dummy1: <BROADCAST,NOARP,SLAVE,UP,LOWER_UP> mtu 1500 qdisc noqueue master bond0 state UNKNOWN\    link/ether 3a:05:d7:ca:fa:13 brd ff:ff:ff:ff:ff:ff promiscuity 0 \    dummy \    bond_slave state ACTIVE`)
	if !ok || d.name != "dummy1" || d.kind != "dummy" {
		t.Fatalf("%+v", d)
	}
	d, _ = parseIPDetail(`2: ens192: <BROADCAST,MULTICAST,SLAVE,UP,LOWER_UP> mtu 1500\    link/ether 00:50:56:00:00:01 brd ff:ff:ff:ff:ff:ff promiscuity 0 \    bond_slave state ACTIVE mii_status UP addrgenmode eui64`)
	if d.kind != "" {
		t.Fatalf("a physical port is no kind: %+v", d)
	}
}

var ndTools = []string{"networkctl", "networkd-active", "systemd-255"}

const ndEth0 = `# by hand
[Match]
Name=eth0

[Network]
Address=10.0.0.5/24
Gateway=10.0.0.1
DNS=1.1.1.1
LLDP=yes

[Route]
Destination=172.16.0.0/12
Gateway=10.0.0.254
Table=100
`

func TestNetworkdEdit(t *testing.T) {
	files := map[string]string{ndEtc + "10-eth0.network": ndEth0,
		"/usr/lib/systemd/network/80-container-host0.network": "[Match]\nName=host0\nVirtualization=container\n\n[Network]\nDHCP=yes\n"}
	s := parse(t, gather(ndTools, npLinks, files, ""))
	if s.Info.Backend != Networkd || s.Info.BackendName != "systemd-networkd" {
		t.Fatal(s.Info.Backend)
	}
	// host0 is not there and its file is a default from /usr/lib: not listed.
	if len(s.Info.Ifaces) != 1 {
		t.Fatalf("%+v", s.Info.Ifaces)
	}
	eth0 := find(s.Info.Ifaces, "eth0")
	if eth0 == nil || eth0.Gateway4 != "10.0.0.1" || !slices.Equal(eth0.Addrs, []string{"10.0.0.5/24"}) || !slices.Equal(eth0.DNS, []string{"1.1.1.1"}) ||
		!slices.Equal(eth0.Kept, []string{"1 route nâng cao", "Network: LLDP"}) {
		t.Fatalf("%+v", s.Info.Ifaces)
	}
	want := clean(s.Info.Ifaces)
	find(want, "eth0").Addrs = []string{"10.0.0.6/24"}
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Writes) != 1 || p.Writes[0].Path != ndEtc+"10-eth0.network" {
		t.Fatalf("%+v", p.Writes)
	}
	if d := Diff(ndEth0, string(p.Writes[0].Data)); d != "  \n  [Network]\n- Address=10.0.0.5/24\n+ Address=10.0.0.6/24\n  Gateway=10.0.0.1\n  DNS=1.1.1.1\n" {
		t.Fatalf("diff:\n%s", d)
	}
	if !slices.Equal(p.Verify, []string{"networkctl reload"}) || !slices.Equal(p.Post, []string{"networkctl reconfigure eth0"}) || len(p.Pre) != 0 {
		t.Fatalf("pre %q verify %q post %q", p.Pre, p.Verify, p.Post)
	}
	if !strings.Contains(p.Warnings[0], "SSH") {
		t.Fatalf("warnings %q", p.Warnings)
	}
	sameIfaces(t, reparse(t, s, p, ndTools, npLinks).Info.Ifaces, want)

	// Gateway, routes, DNS, search, MTU, DHCPv6: the route with a table stays.
	want = clean(s.Info.Ifaces)
	e := find(want, "eth0")
	e.Gateway4, e.Gateway6, e.DHCP6 = "10.0.0.2", "fe80::1", true
	e.Routes = []Route{{To: "192.168.50.0/24", Via: "10.0.0.250", Metric: 50}}
	e.DNS, e.Search, e.MTU = []string{"9.9.9.9", "2620:fe::fe"}, []string{"corp.local"}, 9000
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	exp := `# by hand
[Match]
Name=eth0

[Link]
MTUBytes=9000

[Network]
Address=10.0.0.5/24
Gateway=10.0.0.2
Gateway=fe80::1
DNS=9.9.9.9 2620:fe::fe
LLDP=yes
DHCP=ipv6
Domains=corp.local

[Route]
Destination=172.16.0.0/12
Gateway=10.0.0.254
Table=100

[Route]
Destination=192.168.50.0/24
Gateway=10.0.0.250
Metric=50
`
	if got := string(p.Writes[0].Data); got != exp {
		t.Fatalf("got\n%s\ndiff\n%s", got, Diff(exp, got))
	}
	sameIfaces(t, reparse(t, s, p, ndTools, npLinks).Info.Ifaces, want)

	if _, err := s.Plan(clean(s.Info.Ifaces)); err != ErrNoChange {
		t.Fatalf("no change: %v", err)
	}
}

func TestNetworkdBondVLANBridge(t *testing.T) {
	s := parse(t, gather(ndTools, npLinks, map[string]string{ndEtc + "10-eth0.network": ndEth0}, ""))
	want := append(clean(s.Info.Ifaces),
		Iface{Name: "bond0", Kind: Bond, Members: []string{"eth1", "eth2"}, BondMode: "802.3ad", BondMiimon: 100, BondLACP: "fast", BondHash: "layer3+4", MTU: 9000},
		Iface{Name: "bond0.20", Kind: VLAN, VLANLink: "bond0", VLANID: 20, Addrs: []string{"10.20.0.5/24"}},
		Iface{Name: "br0", Kind: Bridge, DHCP4: true, STP: true},
	)
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range p.Writes {
		if w.Old != nil || w.Mode != "644" {
			t.Fatalf("%s: old %q mode %q", w.Path, w.Old, w.Mode)
		}
		got[strings.TrimPrefix(w.Path, ndEtc)] = string(w.Data)
	}
	exp := map[string]string{
		"10-bond0.network":    "[Match]\nName=bond0\n\n[Link]\nMTUBytes=9000\n\n[Network]\nVLAN=bond0.20\n",
		"10-bond0.netdev":     "[NetDev]\nName=bond0\nKind=bond\n\n[Bond]\nMode=802.3ad\nMIIMonitorSec=100ms\nLACPTransmitRate=fast\nTransmitHashPolicy=layer3+4\n",
		"10-bond0.20.network": "[Match]\nName=bond0.20\n\n[Network]\nAddress=10.20.0.5/24\n",
		"10-bond0.20.netdev":  "[NetDev]\nName=bond0.20\nKind=vlan\n\n[VLAN]\nId=20\n",
		"10-br0.network":      "[Match]\nName=br0\n\n[Network]\nDHCP=ipv4\n",
		"10-br0.netdev":       "[NetDev]\nName=br0\nKind=bridge\n\n[Bridge]\nSTP=yes\n",
		"10-eth1.network":     "[Match]\nName=eth1\n\n[Network]\nBond=bond0\n",
		"10-eth2.network":     "[Match]\nName=eth2\n\n[Network]\nBond=bond0\n",
	}
	if !reflect.DeepEqual(got, exp) {
		for k := range exp {
			if got[k] != exp[k] {
				t.Errorf("%s:\n%s\nwant\n%s", k, got[k], exp[k])
			}
		}
		t.Fatalf("files %d, want %d", len(got), len(exp))
	}
	if !slices.Equal(p.Post, []string{"networkctl reconfigure eth1 eth2"}) {
		t.Fatalf("post %q", p.Post)
	}
	links := append(slices.Clone(npLinks), link{name: "bond0", kind: "bond"}, link{name: "bond0.20", kind: "vlan"}, link{name: "br0", kind: "bridge"})
	links[2].master, links[3].master = "bond0", "bond0"
	after := reparse(t, s, p, ndTools, links)
	sameIfaces(t, after.Info.Ifaces, append(want, Iface{Name: "eth1", Kind: Ethernet}, Iface{Name: "eth2", Kind: Ethernet}))

	// To active-backup: the 802.3ad options go, the primary is said by
	// the port, the bond is made anew and its ports join again.
	want = clean(after.Info.Ifaces)
	b := find(want, "bond0")
	b.BondMode, b.BondPrimary, b.BondUpDelay = "active-backup", "eth2", 200
	if p, err = after.Plan(want); err != nil {
		t.Fatal(err)
	}
	for _, w := range p.Writes {
		switch strings.TrimPrefix(w.Path, ndEtc) {
		case "10-bond0.netdev":
			if d := string(w.Data); d != "[NetDev]\nName=bond0\nKind=bond\n\n[Bond]\nMode=active-backup\nMIIMonitorSec=100ms\nUpDelaySec=200ms\n" {
				t.Fatalf("%s", d)
			}
		case "10-eth2.network":
			if d := string(w.Data); d != "[Match]\nName=eth2\n\n[Network]\nBond=bond0\nPrimarySlave=yes\n" {
				t.Fatalf("%s", d)
			}
		default:
			t.Fatalf("writes %s", w.Path)
		}
	}
	if !slices.Equal(p.Pre, []string{"ip link delete bond0 2>/dev/null || true"}) || !slices.Equal(p.Post, []string{"systemctl restart systemd-networkd"}) {
		t.Fatalf("pre %q post %q", p.Pre, p.Post)
	}
	sameIfaces(t, reparse(t, after, p, ndTools, links).Info.Ifaces, want)

	// Deleting the VLAN and the bridge: their files go, the link forgets the VLAN.
	want = clean(after.Info.Ifaces)
	want = slices.DeleteFunc(want, func(f Iface) bool { return f.Name == "bond0.20" || f.Name == "br0" })
	find(want, "bond0").Members = []string{"eth1"}
	if p, err = after.Plan(want); err != nil {
		t.Fatal(err)
	}
	var deleted []string
	for _, w := range p.Writes {
		if w.Delete {
			deleted = append(deleted, strings.TrimPrefix(w.Path, ndEtc))
		}
	}
	slices.Sort(deleted)
	if !slices.Equal(deleted, []string{"10-bond0.20.netdev", "10-bond0.20.network", "10-br0.netdev", "10-br0.network"}) {
		t.Fatalf("deleted %q", deleted)
	}
	if !slices.Equal(p.Pre, []string{"ip link set dev eth2 nomaster 2>/dev/null || true"}) ||
		!slices.Equal(p.Post, []string{"networkctl reconfigure eth2 bond0", "ip link delete bond0.20 2>/dev/null || true", "ip link delete br0 2>/dev/null || true"}) {
		t.Fatalf("pre %q post %q", p.Pre, p.Post)
	}
	sameIfaces(t, reparse(t, after, p, ndTools, links).Info.Ifaces, want)
}

func TestNetworkdSharedFiles(t *testing.T) {
	files := map[string]string{
		ndEtc + "50-en.network":                    "[Match]\nName=eth*\n\n[Network]\nDHCP=yes\n\n[DHCPv4]\nUseDomains=yes\n",
		"/run/systemd/network/10-eth2.network":     "[Match]\nName=eth2\n\n[Network]\nAddress=10.2.0.5/24\n",
		"/usr/lib/systemd/network/20-eth0.network": "[Match]\nName=eth0\n\n[Network]\nDHCP=no\n",
		ndEtc + "20-eth0.network":                  "", // masks the one above
		ndEtc + "30-skip.network":                  "[Match]\nName=eth0\nMACAddress=00:00:00:00:00:99\n\n[Network]\nDHCP=no\n",
	}
	s := parse(t, gather(ndTools, npLinks, files, ""))
	sameIfaces(t, s.Info.Ifaces, []Iface{
		{Name: "eth0", Kind: Ethernet, DHCP4: true, DHCP6: true},
		{Name: "eth1", Kind: Ethernet, DHCP4: true, DHCP6: true},
		{Name: "eth2", Kind: Ethernet, Addrs: []string{"10.2.0.5/24"}},
	})
	if k := find(s.Info.Ifaces, "eth1").Kept; len(k) != 2 || !strings.Contains(k[0], "cấu hình chung "+ndEtc+"50-en.network") || k[1] != "DHCPv4: UseDomains" {
		t.Fatalf("kept %q", k)
	}
	if k := find(s.Info.Ifaces, "eth2").Kept; len(k) != 1 || !strings.Contains(k[0], "chỉ đọc") {
		t.Fatalf("kept %q", k)
	}
	want := clean(s.Info.Ifaces)
	e1 := find(want, "eth1")
	e1.DHCP4, e1.DHCP6, e1.Addrs = false, false, []string{"10.1.0.5/24"}
	find(want, "eth2").MTU = 1400
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range p.Writes {
		got[w.Path] = string(w.Data)
	}
	exp := map[string]string{
		ndEtc + "10-eth1.network": "[Match]\nName=eth1\n\n[Network]\nAddress=10.1.0.5/24\n\n[DHCPv4]\nUseDomains=yes\n",
		ndEtc + "10-eth2.network": "[Match]\nName=eth2\n\n[Link]\nMTUBytes=1400\n\n[Network]\nAddress=10.2.0.5/24\n",
	}
	if !reflect.DeepEqual(got, exp) {
		t.Fatalf("%q", got)
	}
	sameIfaces(t, reparse(t, s, p, ndTools, npLinks).Info.Ifaces, want)
}

func TestNetworkdShutdown(t *testing.T) {
	s := parse(t, gather(ndTools, npLinks, map[string]string{ndEtc + "10-eth0.network": ndEth0, ndEtc + "10-eth1.network": "[Match]\nName=eth1\n\n[Network]\nDHCP=yes\n"}, ""))
	want := clean(s.Info.Ifaces)
	find(want, "eth1").Down = true
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if d := string(p.Writes[0].Data); d != "[Match]\nName=eth1\n\n[Link]\nActivationPolicy=down\n\n[Network]\nDHCP=yes\n" {
		t.Fatalf("%s", d)
	}
	if !slices.Equal(p.Post, []string{"networkctl reconfigure eth1", "ip link set dev eth1 down 2>/dev/null || true"}) {
		t.Fatalf("post %q", p.Post)
	}
	down := reparse(t, s, p, ndTools, npLinks)
	if !find(down.Info.Ifaces, "eth1").Down {
		t.Fatal("not down")
	}
	want = clean(down.Info.Ifaces)
	find(want, "eth1").Down = false
	if p, err = down.Plan(want); err != nil {
		t.Fatal(err)
	}
	if d := string(p.Writes[0].Data); d != "[Match]\nName=eth1\n\n[Network]\nDHCP=yes\n" {
		t.Fatalf("%s", d)
	}

	// Before systemd 248 there is no ActivationPolicy.
	old := parse(t, gather([]string{"networkctl", "networkd-active", "systemd-245"}, npLinks, map[string]string{ndEtc + "10-eth1.network": "[Match]\nName=eth1\n"}, ""))
	want = []Iface{{Name: "eth1", Kind: Ethernet, Down: true}}
	if _, err := old.Plan(want); err == nil || !strings.Contains(err.Error(), "ActivationPolicy") {
		t.Fatal(err)
	}
}

func TestNetworkdChosen(t *testing.T) {
	// Debian with networkd running and an interfaces file with only lo.
	s := parse(t, gather(append([]string{"ifup"}, ndTools...), npLinks, map[string]string{eniMain: "auto lo\niface lo inet loopback\n"}, ""))
	if s.Info.Backend != Networkd {
		t.Fatal(s.Info.Backend)
	}
	// ifupdown when it configures something and networkd has no files.
	s = parse(t, gather(append([]string{"ifup"}, ndTools...), eniLinks, map[string]string{eniMain: eniDebian}, ""))
	if s.Info.Backend != IfUpDown {
		t.Fatal(s.Info.Backend)
	}
	// Ubuntu: netplan renders to networkd.
	s = parse(t, gather(append([]string{"netplan"}, ndTools...), npLinks, map[string]string{"/etc/netplan/50-cloud-init.yaml": npBase,
		"/run/systemd/network/10-netplan-eth0.network": "[Match]\nName=eth0\n"}, ""))
	if s.Info.Backend != Netplan {
		t.Fatal(s.Info.Backend)
	}
}

var rhTools = []string{"ifup", "network-scripts"}

var rhFiles = map[string]string{
	icRHELDir + "ifcfg-lo": "DEVICE=lo\nIPADDR=127.0.0.1\n",
	icRHELDir + "ifcfg-eth0": `# Generated by hand
TYPE=Ethernet
BOOTPROTO=none
NAME=eth0
UUID=5fb06bd0-0bb0-7ffb-45f1-d6edd65f3e03
DEVICE=eth0
ONBOOT=yes
IPADDR=10.0.0.5
PREFIX=24
GATEWAY=10.0.0.1
DNS1=1.1.1.1
HWADDR=00:00:00:00:00:01
`,
	icRHELDir + "route-eth0":  "172.16.0.0/12 via 10.0.0.254 table 100\n10.60.0.0/16 via 10.0.0.250 metric 7\n",
	icRHELDir + "ifcfg-bond0": "DEVICE=bond0\nTYPE=Bond\nBONDING_MASTER=yes\nBONDING_OPTS=\"mode=802.3ad miimon=100 lacp_rate=fast xmit_hash_policy=layer3+4 ad_select=bandwidth\"\nBOOTPROTO=none\nIPADDR0=10.1.0.5\nPREFIX0=24\nONBOOT=yes\n",
	icRHELDir + "ifcfg-eth1":  "DEVICE=eth1\nMASTER=bond0\nSLAVE=yes\nBOOTPROTO=none\nONBOOT=yes\n",
	icRHELDir + "ifcfg-eth2":  "DEVICE=eth2\nMASTER=bond0\nSLAVE=yes\nBOOTPROTO=none\nONBOOT=yes\n",
	"/etc/sysconfig/network":  "NETWORKING=yes\n",
}

var icLinks = []link{{name: "lo", kind: "lo"}, {name: "eth0", mac: "00:00:00:00:00:01", addrs: []string{"10.0.0.5/24"}},
	{name: "eth1", master: "bond0"}, {name: "eth2", master: "bond0"}, {name: "eth3"}, {name: "bond0", kind: "bond", addrs: []string{"10.1.0.5/24"}}}

func TestIfcfgRHEL(t *testing.T) {
	s := parse(t, gather(rhTools, icLinks, rhFiles, ""))
	if s.Info.Backend != IfCfg || s.Info.BackendName != "network-scripts (ifcfg)" {
		t.Fatal(s.Info.Backend, s.Info.Notes)
	}
	sameIfaces(t, s.Info.Ifaces, []Iface{
		{Name: "bond0", Kind: Bond, Addrs: []string{"10.1.0.5/24"}, Members: []string{"eth1", "eth2"}, BondMode: "802.3ad", BondMiimon: 100, BondLACP: "fast", BondHash: "layer3+4"},
		{Name: "eth0", Kind: Ethernet, Addrs: []string{"10.0.0.5/24"}, Gateway4: "10.0.0.1", DNS: []string{"1.1.1.1"}, Routes: []Route{{To: "10.60.0.0/16", Via: "10.0.0.250", Metric: 7}}},
		{Name: "eth1", Kind: Ethernet}, {Name: "eth2", Kind: Ethernet},
	})
	if k := find(s.Info.Ifaces, "eth0").Kept; !slices.Equal(k, []string{"1 route nâng cao", "HWADDR"}) {
		t.Fatalf("kept %q", k)
	}
	if k := find(s.Info.Ifaces, "bond0").Kept; !slices.Equal(k, []string{"bond: ad_select"}) {
		t.Fatalf("kept %q", k)
	}

	// One address: two lines change, the rest stays; down and up.
	want := clean(s.Info.Ifaces)
	e := find(want, "eth0")
	e.Addrs = []string{"10.0.0.6/24", "10.0.0.7/24"}
	e.Search = []string{"corp.local"}
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Writes) != 1 {
		t.Fatalf("%+v", p.Writes)
	}
	if d := Diff(rhFiles[icRHELDir+"ifcfg-eth0"], string(p.Writes[0].Data)); d != "  DEVICE=eth0\n  ONBOOT=yes\n- IPADDR=10.0.0.5\n+ IPADDR=10.0.0.6\n  PREFIX=24\n  GATEWAY=10.0.0.1\n  DNS1=1.1.1.1\n  HWADDR=00:00:00:00:00:01\n+ DOMAIN=corp.local\n+ IPADDR1=10.0.0.7\n+ PREFIX1=24\n" {
		t.Fatalf("diff\n%s", d)
	}
	if !slices.Equal(p.Pre, []string{"ifdown eth0 2>/dev/null || true"}) || !slices.Equal(p.Post, []string{"ifup eth0"}) ||
		!slices.Equal(p.Verify, []string{"sh -n " + icRHELDir + "ifcfg-eth0"}) || !slices.Equal(p.Undo, []string{"ifup eth0 2>/dev/null || true"}) {
		t.Fatalf("pre %q verify %q post %q", p.Pre, p.Verify, p.Post)
	}
	sameIfaces(t, reparse(t, s, p, rhTools, icLinks).Info.Ifaces, want)

	// Routes and gateway: the route with a table stays; IPv6 too.
	want = clean(s.Info.Ifaces)
	e = find(want, "eth0")
	e.Routes = []Route{{To: "10.70.0.0/16", Via: "10.0.0.251"}, {To: "fd00:70::/48", Via: "fd00::1", Metric: 5}}
	e.Addrs = append(e.Addrs, "fd00::5/64")
	e.Gateway6, e.DHCP6 = "fd00::1", false
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range p.Writes {
		got[strings.TrimPrefix(w.Path, icRHELDir)] = string(w.Data)
	}
	if got["route-eth0"] != "172.16.0.0/12 via 10.0.0.254 table 100\n10.70.0.0/16 via 10.0.0.251 dev eth0\n" || got["route6-eth0"] != "fd00:70::/48 via fd00::1 dev eth0 metric 5\n" ||
		!strings.Contains(got["ifcfg-eth0"], "\nIPV6INIT=yes\nIPV6_AUTOCONF=no\nIPV6ADDR=fd00::5/64\nIPV6_DEFAULTGW=fd00::1\n") {
		t.Fatalf("%q", got)
	}
	sameIfaces(t, reparse(t, s, p, rhTools, icLinks).Info.Ifaces, want)

	// Bond to active-backup, eth2 out of it into a new bridge, a VLAN.
	want = clean(s.Info.Ifaces)
	b := find(want, "bond0")
	b.BondMode, b.BondPrimary, b.BondLACP, b.Members = "active-backup", "eth1", "", []string{"eth1"}
	want = append(want, Iface{Name: "br0", Kind: Bridge, Members: []string{"eth2", "eth3"}, DHCP4: true, STP: true},
		Iface{Name: "eth0.100", Kind: VLAN, VLANLink: "eth0", VLANID: 100, Addrs: []string{"10.100.0.5/24"}})
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	got = map[string]string{}
	for _, w := range p.Writes {
		got[strings.TrimPrefix(w.Path, icRHELDir)] = string(w.Data)
	}
	exp := map[string]string{
		"ifcfg-bond0":    strings.Replace(rhFiles[icRHELDir+"ifcfg-bond0"], `"mode=802.3ad miimon=100 lacp_rate=fast xmit_hash_policy=layer3+4 ad_select=bandwidth"`, `"mode=active-backup miimon=100 primary=eth1"`, 1),
		"ifcfg-eth2":     "DEVICE=eth2\nBOOTPROTO=none\nONBOOT=yes\nBRIDGE=br0\n",
		"ifcfg-eth3":     "DEVICE=eth3\nNAME=eth3\nTYPE=Ethernet\nBOOTPROTO=none\nONBOOT=yes\nBRIDGE=br0\n",
		"ifcfg-br0":      "DEVICE=br0\nNAME=br0\nTYPE=Bridge\nBOOTPROTO=dhcp\nONBOOT=yes\nSTP=yes\n",
		"ifcfg-eth0.100": "DEVICE=eth0.100\nNAME=eth0.100\nBOOTPROTO=none\nONBOOT=yes\nIPADDR=10.100.0.5\nPREFIX=24\nVLAN=yes\nPHYSDEV=eth0\nVLAN_ID=100\nVID=100\n",
	}
	if !reflect.DeepEqual(got, exp) {
		for k := range got {
			if got[k] != exp[k] {
				t.Errorf("%s:\n%s\nwant\n%s", k, got[k], exp[k])
			}
		}
		t.FailNow()
	}
	wantPre := []string{"ifdown bond0 2>/dev/null || true", "ifdown eth2 2>/dev/null || true", "ip link delete bond0 2>/dev/null || true"}
	wantPost := []string{"ifup bond0", "ifup br0", "ifup eth2", "ifup eth3", "ifup eth0.100"}
	if !slices.Equal(p.Pre, wantPre) || !slices.Equal(p.Post, wantPost) {
		t.Fatalf("pre %q post %q", p.Pre, p.Post)
	}
	after := reparse(t, s, p, rhTools, icLinks)
	sameIfaces(t, after.Info.Ifaces, append(want, Iface{Name: "eth3", Kind: Ethernet}))

	// Shut down, then delete the bridge.
	want = clean(after.Info.Ifaces)
	find(want, "eth0").Down = true
	want = slices.DeleteFunc(want, func(f Iface) bool { return f.Name == "br0" })
	if p, err = after.Plan(want); err != nil {
		t.Fatal(err)
	}
	var deleted []string
	for _, w := range p.Writes {
		if w.Delete {
			deleted = append(deleted, w.Path)
		} else if strings.HasSuffix(w.Path, "ifcfg-eth0") && !strings.Contains(string(w.Data), "ONBOOT=no\n") {
			t.Fatalf("%s", w.Data)
		}
	}
	if !slices.Equal(deleted, []string{icRHELDir + "ifcfg-br0"}) {
		t.Fatalf("deleted %q", deleted)
	}
	if !slices.Contains(p.Post, "ifdown eth0 2>/dev/null || true") || !slices.Contains(p.Post, "ip link delete br0 2>/dev/null || true") || slices.Contains(p.Post, "ifup eth0") {
		t.Fatalf("post %q", p.Post)
	}
	sameIfaces(t, reparse(t, after, p, rhTools, icLinks).Info.Ifaces, want)
}

var suseTools = []string{"wicked"}

var suseFiles = map[string]string{
	icSUSEDir + "ifcfg-lo":     "IPADDR='127.0.0.1/8'\nSTARTMODE='nfsroot'\nBOOTPROTO='static'\n",
	icSUSEDir + "ifcfg-eth0":   "BOOTPROTO='static'\nSTARTMODE='auto'\nNAME='Ethernet Card 0'\nBROADCAST=''\nETHTOOL_OPTIONS=''\nIPADDR='10.0.0.5/24'\nMTU=''\nZONE='public'\n",
	icSUSEDir + "routes":       "default 10.0.0.1 - -\n",
	icSUSEDir + "ifroute-eth0": "10.60.0.0/16 10.0.0.250 - - metric 7\n",
	icSUSEDir + "ifcfg-bond0":  "STARTMODE='auto'\nBOOTPROTO='static'\nIPADDR_0='10.1.0.5/24'\nBONDING_MASTER='yes'\nBONDING_SLAVE_0='eth1'\nBONDING_SLAVE_1='eth2'\nBONDING_MODULE_OPTS='mode=active-backup miimon=100'\n",
	icSUSEDir + "ifcfg-eth1":   "BOOTPROTO='none'\nSTARTMODE='hotplug'\n",
	icSUSEDir + "ifcfg-eth2":   "BOOTPROTO='none'\nSTARTMODE='hotplug'\n",
	icSUSEConfig:               "## Type: string\nNETCONFIG_DNS_STATIC_SERVERS=\"1.1.1.1\"\nNETCONFIG_DNS_STATIC_SEARCHLIST=\"\"\n",
}

func TestIfcfgSUSE(t *testing.T) {
	s := parse(t, gather(suseTools, icLinks, suseFiles, ""))
	if s.Info.Backend != IfCfg || s.Info.BackendName != "wicked (ifcfg)" || len(s.Info.Notes) != 1 || !strings.Contains(s.Info.Notes[0], "1.1.1.1") {
		t.Fatal(s.Info.Backend, s.Info.Notes)
	}
	sameIfaces(t, s.Info.Ifaces, []Iface{
		{Name: "bond0", Kind: Bond, Addrs: []string{"10.1.0.5/24"}, Members: []string{"eth1", "eth2"}, BondMode: "active-backup", BondMiimon: 100},
		{Name: "eth0", Kind: Ethernet, Addrs: []string{"10.0.0.5/24"}, Gateway4: "10.0.0.1", Routes: []Route{{To: "10.60.0.0/16", Via: "10.0.0.250", Metric: 7}}},
		{Name: "eth1", Kind: Ethernet}, {Name: "eth2", Kind: Ethernet},
	})
	if k := find(s.Info.Ifaces, "eth0").Kept; !slices.Equal(k, []string{"ZONE"}) {
		t.Fatalf("kept %q", k)
	}
	want := clean(s.Info.Ifaces)
	e := find(want, "eth0")
	e.Addrs = []string{"10.0.0.5/24", "fd00::5/64"}
	e.Gateway4, e.MTU = "10.0.0.2", 9000
	b := find(want, "bond0")
	b.BondMode, b.BondLACP, b.BondHash, b.Members = "802.3ad", "fast", "layer3+4", []string{"eth1", "eth2", "eth3"}
	want = append(want, Iface{Name: "vlan100", Kind: VLAN, VLANLink: "bond0", VLANID: 100, DHCP4: true})
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, w := range p.Writes {
		got[strings.TrimPrefix(w.Path, icSUSEDir)] = string(w.Data)
	}
	exp := map[string]string{
		"ifcfg-eth0":    "BOOTPROTO='static'\nSTARTMODE='auto'\nNAME='Ethernet Card 0'\nBROADCAST=''\nETHTOOL_OPTIONS=''\nIPADDR='10.0.0.5/24'\nMTU='9000'\nZONE='public'\nIPADDR_0='fd00::5/64'\n",
		"ifroute-eth0":  "default 10.0.0.2 - -\n10.60.0.0/16 10.0.0.250 - - metric 7\n",
		"ifcfg-bond0":   "STARTMODE='auto'\nBOOTPROTO='static'\nIPADDR_0='10.1.0.5/24'\nBONDING_MASTER='yes'\nBONDING_SLAVE_0='eth1'\nBONDING_SLAVE_1='eth2'\nBONDING_MODULE_OPTS='mode=802.3ad lacp_rate=fast miimon=100 xmit_hash_policy=layer3+4'\nBONDING_SLAVE_2='eth3'\n",
		"ifcfg-eth3":    "BOOTPROTO='none'\nSTARTMODE='hotplug'\n",
		"ifcfg-vlan100": "BOOTPROTO='dhcp4'\nSTARTMODE='auto'\nETHERDEVICE='bond0'\nVLAN_ID='100'\n",
	}
	exp["routes"] = ""
	delete(got, "routes")
	delete(exp, "routes")
	if !reflect.DeepEqual(got, exp) {
		for k := range got {
			if got[k] != exp[k] {
				t.Errorf("%s:\n%s\nwant\n%s", k, got[k], exp[k])
			}
		}
		t.FailNow()
	}
	var routesGone bool
	for _, w := range p.Writes {
		routesGone = routesGone || (w.Path == icSUSERoutes && !w.Delete && len(w.Data) == 0)
	}
	if !routesGone {
		t.Fatalf("the shared default route stays: %+v", p.Writes)
	}
	if !slices.Equal(p.Post, []string{"wicked ifreload bond0 eth0 vlan100 eth3"}) || len(p.Verify) != 1 || !strings.Contains(p.Verify[0], "wicked show-config all") {
		t.Fatalf("verify %q post %q", p.Verify, p.Post)
	}
	sameIfaces(t, reparse(t, s, p, suseTools, icLinks).Info.Ifaces, append(want, Iface{Name: "eth3", Kind: Ethernet}))

	// DNS is for the whole machine.
	want = clean(s.Info.Ifaces)
	find(want, "eth0").DNS = []string{"9.9.9.9"}
	if _, err := s.Plan(want); err == nil || !strings.Contains(err.Error(), "NETCONFIG_DNS_STATIC_SERVERS") {
		t.Fatal(err)
	}
	// Shut down: STARTMODE manual, taken down.
	want = clean(s.Info.Ifaces)
	find(want, "eth0").Down = true
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if d := string(p.Writes[0].Data); !strings.Contains(d, "STARTMODE='manual'\n") {
		t.Fatalf("%s", d)
	}
	if !slices.Equal(p.Post, []string{"wicked ifreload eth0", "wicked ifdown eth0 2>/dev/null || true", "ip link set dev eth0 down 2>/dev/null || true"}) {
		t.Fatalf("post %q", p.Post)
	}
	if !find(reparse(t, s, p, suseTools, icLinks).Info.Ifaces, "eth0").Down {
		t.Fatal("not down")
	}

	// A new address takes the old one's place; a bridge with STP gets a
	// forward delay wicked accepts.
	want = clean(s.Info.Ifaces)
	find(want, "bond0").Addrs = []string{"10.1.0.9/24"}
	want = append(want, Iface{Name: "br0", Kind: Bridge, STP: true, Addrs: []string{"10.2.0.1/24"}})
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	for _, w := range p.Writes {
		got[strings.TrimPrefix(w.Path, icSUSEDir)] = string(w.Data)
	}
	if !strings.Contains(got["ifcfg-bond0"], "BOOTPROTO='static'\nIPADDR_0='10.1.0.9/24'\nBONDING_MASTER") ||
		!strings.Contains(got["ifcfg-br0"], "BRIDGE_FORWARDDELAY='15'\nBRIDGE_STP='on'\n") {
		t.Fatalf("%s\n%s", got["ifcfg-bond0"], got["ifcfg-br0"])
	}
	// Only the order of the addresses differs: eth0 is left alone.
	s = parse(t, gather(suseTools, icLinks, map[string]string{
		icSUSEDir + "ifcfg-eth0": "BOOTPROTO='static'\nSTARTMODE='auto'\nIPADDR_1='fd00::5/64'\nIPADDR='10.0.0.5/24'\n",
		icSUSEDir + "ifcfg-eth1": "BOOTPROTO='static'\nSTARTMODE='auto'\nIPADDR='10.9.0.5/24'\n",
	}, ""))
	want = clean(s.Info.Ifaces)
	find(want, "eth0").Addrs = []string{"10.0.0.5/24", "fd00::5/64"}
	find(want, "eth1").MTU = 9000
	if p, err = s.Plan(want); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Post, []string{"wicked ifreload eth1"}) {
		t.Fatalf("post %q", p.Post)
	}
}

func TestViewOnly(t *testing.T) {
	for _, c := range []struct {
		tools []string
		files map[string]string
		want  []string
	}{
		{nil, nil, []string{"không nhận ra chương trình quản lý mạng nào trên server (Test Linux)"}},
		{[]string{"netifrc", "dhcpcd"}, nil, []string{"cách server (Test Linux) quản lý mạng", "Thấy: netifrc (Gentoo): cấu hình trong /etc/conf.d/net"}},
		{[]string{"rc.inet1"}, nil, []string{"Thấy: rc.inet1 (Slackware)"}},
		{[]string{"dhcpcd", "rc.local-net"}, nil, []string{"Thấy: lệnh ip/ifconfig trong /etc/rc.local"}},
		{[]string{"dhcpcd", "run-dhcpcd"}, nil, []string{"Thấy: dhcpcd: cấu hình trong /etc/dhcpcd.conf"}},
		{nil, map[string]string{eniMain: eniDebian}, []string{"không có lệnh ifup"}},
		{[]string{"nmcli"}, map[string]string{icRHELDir + "ifcfg-eth0": "DEVICE=eth0\n"}, []string{"không có network-scripts", "NetworkManager đã cài nhưng không chạy"}},
	} {
		s := parse(t, gather(c.tools, eniLinks, c.files, ""))
		if s.Info.Backend != "" || len(s.Info.Ifaces) != 0 {
			t.Fatalf("%v: %s", c.tools, s.Info.Backend)
		}
		all := strings.Join(s.Info.Notes, "\n")
		for _, w := range c.want {
			if !strings.Contains(all, w) {
				t.Errorf("%v: no %q in\n%s", c.tools, w, all)
			}
		}
		if len(c.tools) == 2 && c.tools[0] == "netifrc" && strings.Contains(all, "dhcpcd.conf") {
			t.Errorf("dhcpcd is only named when nothing else is found:\n%s", all)
		}
	}
	// BusyBox ifup has no ifquery: the files are checked with ifup -n, and
	// addresses get a netmask, which it needs.
	s := parse(t, gather([]string{"ifup"}, eniLinks, map[string]string{eniMain: eniDebian}, ""))
	want := clean(s.Info.Ifaces)
	want[0].MTU = 9000
	p, err := s.Plan(want)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.Verify, []string{"ifup -n -a >/dev/null"}) || !strings.Contains(string(p.Writes[0].Data), "\taddress 10.0.0.5\n\tnetmask 255.255.255.0\n") {
		t.Fatalf("verify %q\n%s", p.Verify, p.Writes[0].Data)
	}
	sameIfaces(t, reparse(t, s, p, []string{"ifup"}, eniLinks).Info.Ifaces, want)
}
