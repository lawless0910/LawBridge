package netcfg

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// GatherScript prints, in sections, what Parse needs: the interfaces, the
// saved configuration files and NetworkManager's connections. It changes
// nothing, except removing what an apply cut off by a lost connection
// left in /tmp. Run it as root with sh: netplan files are root-only.
//
// It is plain POSIX sh that BusyBox runs too. Interfaces come from
// "ip -j" where iproute2 has it; elsewhere (BusyBox ip, the old iproute2
// of CentOS 7) from /sys/class/net, /proc/net/vlan and "ip -o addr".
const GatherScript = `export LC_ALL=C
find /tmp -maxdepth 1 -name 'netcfg.*' -mmin +10 -exec rm -rf {} + 2>/dev/null
if printf x | base64 -w0 >/dev/null 2>&1; then b64() { base64 -w0; }; else b64() { base64 | tr -d '\n'; }; fi
echo @@os
( . /etc/os-release 2>/dev/null; [ -n "$PRETTY_NAME" ] && echo "$PRETTY_NAME" || cat /etc/slackware-version /etc/gentoo-release 2>/dev/null | head -n1 )
if ip -j link show lo 2>/dev/null | grep -q '^\[' && ip -j addr show lo 2>/dev/null | grep -q '^\['; then
echo @@links
ip -j -d link show 2>&1
echo @@addrs
ip -j addr show 2>&1
else
echo @@syslinks
for d in /sys/class/net/*; do
  [ -d "$d" ] || continue
  echo "@link ${d##*/}"
  for k in ifindex iflink type mtu operstate address carrier; do echo "$k=$(cat "$d/$k" 2>/dev/null)"; done
  m=$(readlink "$d/master" 2>/dev/null) && echo "master=${m##*/}"
  [ -f "$d/bonding/mode" ] && echo "bond=$(cat "$d/bonding/mode" 2>/dev/null)"
  [ -d "$d/bridge" ] && echo "bridge=1"
  [ -e "$d/tun_flags" ] && echo "tun=1"
  sed -n 's/^DEVTYPE=/devtype=/p' "$d/uevent" 2>/dev/null
done
echo @@vlans
cat /proc/net/vlan/config 2>/dev/null
echo @@iplinks
ip -d -o link show 2>/dev/null
echo @@textaddrs
ip -o addr show 2>&1
fi
echo @@sys
for d in /sys/class/net/*; do
  n=${d##*/}; s=$(cat "$d/speed" 2>/dev/null) || s=-1
  w=0; [ -d "$d/wireless" ] && w=1
  p=0; [ -e "$d/device" ] && p=1
  echo "$n ${s:--1} $w $p"
done
echo @@tools
for c in netplan nmcli ifup ifreload ifquery networkctl wicked netctl connmanctl dhcpcd; do command -v $c >/dev/null 2>&1 && echo $c; done
for d in dhcpcd dhclient udhcpc connmand iwd; do grep -qsx "$d" /proc/[0-9]*/comm && echo "run-$d"; done
[ -e /etc/init.d/net.lo ] && echo netifrc
[ -f /etc/rc.d/rc.inet1.conf ] && echo rc.inet1
ls /etc/netctl 2>/dev/null | grep -qv -e '^examples$' -e '^hooks$' -e '^interfaces$' && echo netctl-profiles
for f in /etc/rc.local /etc/rc.d/rc.local; do
  grep -v '^[[:space:]]*#' "$f" 2>/dev/null | grep -qE '(^|[;&|[:space:]])(ip[[:space:]]+(-[0-9a-z]+[[:space:]]+)*(a|ad|addr|address|l|li|link|r|ro|route)[[:space:]]|ifconfig[[:space:]]|route[[:space:]]+add)' && echo rc.local-net && break
done
systemctl is-active NetworkManager >/dev/null 2>&1 && echo nm-active
[ -x /etc/sysconfig/network-scripts/ifup-eth ] && echo network-scripts
systemctl is-active systemd-networkd >/dev/null 2>&1 && echo networkd-active
v=$(networkctl --version 2>/dev/null | sed -n '1s/^systemd \([0-9][0-9]*\).*/\1/p'); [ -n "$v" ] && echo "systemd-$v"
echo @@files
for f in /etc/netplan/*.yaml /etc/netplan/*.yml /etc/network/interfaces /etc/network/interfaces.d/* \
  /etc/systemd/network/*.network /etc/systemd/network/*.netdev /run/systemd/network/*.network /run/systemd/network/*.netdev \
  /usr/local/lib/systemd/network/*.network /usr/local/lib/systemd/network/*.netdev /usr/lib/systemd/network/*.network \
  /usr/lib/systemd/network/*.netdev /lib/systemd/network/*.network /lib/systemd/network/*.netdev \
  /etc/sysconfig/network-scripts/ifcfg-* /etc/sysconfig/network-scripts/route-* /etc/sysconfig/network-scripts/route6-* \
  /etc/sysconfig/network /etc/sysconfig/network/ifcfg-* /etc/sysconfig/network/ifroute-* /etc/sysconfig/network/routes \
  /etc/sysconfig/network/config; do
  [ -f "$f" ] || [ -L "$f" ] || continue
  echo "@file $(stat -c %a "$f") $f"
  b64 < "$f" 2>/dev/null; echo
done
echo @@nm
if systemctl is-active NetworkManager >/dev/null 2>&1 && command -v nmcli >/dev/null 2>&1; then
  for u in $(nmcli -t -f UUID connection show); do
    echo "@conn $u"
    nmcli -t connection show "$u"
  done
fi
echo @@end
`

// File is a configuration file as read from the server.
type File struct {
	Data []byte
	Mode string // octal, as stat prints it
}

// Snapshot is everything GatherScript found, parsed.
type Snapshot struct {
	Info      Info
	Files     map[string]File
	Tools     map[string]bool
	conns     []nmConn
	netplan   *netplanState
	eni       *eniState
	icSUSE    bool
	sysPhys   map[string]bool
	sysWifi   map[string]bool
	sshClient string
}

// Parse reads GatherScript's output. sshConn is $SSH_CONNECTION of the
// session, used to find the interface holding it.
func Parse(out, sshConn string) (*Snapshot, error) {
	sec := map[string][]string{}
	cur := ""
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, "@@") {
			cur = line[2:]
			if _, ok := sec[cur]; !ok {
				sec[cur] = nil // there, even if empty
			}
			continue
		}
		sec[cur] = append(sec[cur], line)
	}
	if _, ok := sec["end"]; !ok && !strings.Contains(out, "@@end") {
		return nil, fmt.Errorf("không đọc hết được thông tin mạng của server")
	}
	s := &Snapshot{Files: map[string]File{}, Tools: map[string]bool{}, sysPhys: map[string]bool{}, sysWifi: map[string]bool{}}
	s.Info.OS = strings.TrimSpace(strings.Join(sec["os"], " "))
	for _, t := range sec["tools"] {
		s.Tools[strings.TrimSpace(t)] = true
	}
	speeds := map[string]int{}
	for _, l := range sec["sys"] {
		f := strings.Fields(l)
		if len(f) != 4 {
			continue
		}
		if n, err := strconv.Atoi(f[1]); err == nil && n > 0 {
			speeds[f[0]] = n
		}
		s.sysWifi[f[0]] = f[2] == "1"
		s.sysPhys[f[0]] = f[3] == "1"
	}
	var links []Link
	if _, ok := sec["syslinks"]; ok {
		ls, as := sysLinks(sec["syslinks"], sec["vlans"], sec["iplinks"], sec["textaddrs"], s.sysWifi)
		links = classify(ls, as, s.sysPhys, s.sysWifi)
	} else {
		var err error
		if links, err = parseLinks(strings.Join(sec["links"], "\n"), strings.Join(sec["addrs"], "\n"), s.sysPhys, s.sysWifi); err != nil {
			return nil, err
		}
	}
	for i := range links {
		links[i].Speed = speeds[links[i].Name]
	}
	s.Info.Links = links

	files := sec["files"]
	for i := 0; i+1 < len(files); i++ {
		if !strings.HasPrefix(files[i], "@file ") {
			continue
		}
		mode, path, _ := strings.Cut(strings.TrimPrefix(files[i], "@file "), " ")
		b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files[i+1]))
		if err != nil {
			return nil, fmt.Errorf("đọc %s: %v", path, err)
		}
		s.Files[path] = File{Data: b, Mode: mode}
		i++
	}
	s.conns = parseNM(sec["nm"])

	h := sha256.New()
	paths := make([]string, 0, len(s.Files))
	for p := range s.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00", p, s.Files[p].Mode, s.Files[p].Data)
	}
	for _, l := range sec["nm"] {
		if !strings.HasPrefix(l, "GENERAL.") { // live state changes on its own
			fmt.Fprintln(h, l)
		}
	}
	s.Info.Version = hex.EncodeToString(h.Sum(nil))[:16]

	if f := strings.Fields(sshConn); len(f) >= 3 {
		s.sshClient = f[0]
		if a, err := netip.ParseAddr(f[2]); err == nil {
			s.Info.SSHAddr = a.Unmap().String()
			for _, l := range links {
				for _, p := range l.Addrs {
					if pp, err := netip.ParsePrefix(p); err == nil && pp.Addr() == a.Unmap() {
						s.Info.SSHIface = l.Name
					}
				}
			}
		}
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

// load picks the backend and reads its configuration.
func (s *Snapshot) load() error {
	netplanFiles := s.paths("/etc/netplan/")
	np, err := readNetplan(s.Files, netplanFiles, s.Info.Links)
	if err != nil {
		return err
	}
	nmActive := s.Tools["nm-active"] && s.Tools["nmcli"]
	_, hasENI := s.Files["/etc/network/interfaces"]
	var eni *eniState
	if hasENI {
		if eni, err = readENI(s.Files); err != nil {
			return err
		}
	}
	// networkd, when it runs: if it has files of its own in /etc, or
	// nothing else (ifupdown, netplan) has a say.
	ndActive := s.Tools["networkd-active"]
	ndOwn := len(s.paths(ndEtc)) > 0
	useND := ndActive && (ndOwn || ((eni == nil || len(eni.order) == 0) && !s.Tools["netplan"]))
	switch {
	case s.Tools["netplan"] && np.defines() && !(np.renderer == "NetworkManager" && nmActive):
		s.netplan = np
		s.Info.Backend, s.Info.BackendName = Netplan, "netplan"
		s.Info.Ifaces = np.ifaces()
		s.Info.Notes = append(s.Info.Notes, np.notes...)
	case nmActive:
		s.Info.Backend, s.Info.BackendName = NM, "NetworkManager"
		s.Info.Ifaces = nmIfaces(s.conns, s.Info.Links)
	case useND:
		s.useNetworkd()
	case hasENI && s.Tools["ifup"]:
		s.eni = eni
		s.eni.v2 = s.Tools["ifreload"]
		s.eni.query = s.Tools["ifquery"]
		s.Info.Backend, s.Info.BackendName = IfUpDown, "ifupdown"
		if s.eni.v2 {
			s.Info.BackendName = "ifupdown2"
		}
		s.Info.Ifaces = eni.ifaces()
		s.Info.Notes = append(s.Info.Notes, eni.notes...)
	case s.Tools["network-scripts"] && s.Tools["ifup"]:
		s.useIfcfg(false)
	case s.Tools["wicked"]:
		s.useIfcfg(true)
	case s.Tools["netplan"]:
		s.netplan = np
		s.Info.Backend, s.Info.BackendName = Netplan, "netplan"
	case ndActive:
		s.useNetworkd()
	default:
		s.Info.Notes = append(s.Info.Notes, s.viewOnly(hasENI)...)
	}
	if s.Info.Ifaces == nil {
		s.Info.Ifaces = []Iface{}
	}
	return nil
}

// viewOnly says why the tool cannot change this server's network: what
// manages it there, and how to change it by hand. Nothing is left unsaid:
// when nothing is recognised, that is said too.
func (s *Snapshot) viewOnly(hasENI bool) []string {
	os := s.Info.OS
	if os == "" {
		os = "không rõ bản Linux"
	}
	var found []string
	add := func(t string) { found = append(found, t) }
	if s.Tools["netifrc"] {
		add("netifrc (Gentoo): cấu hình trong /etc/conf.d/net, áp dụng bằng /etc/init.d/net.<card> restart")
	}
	if s.Tools["rc.inet1"] {
		add("rc.inet1 (Slackware): cấu hình trong /etc/rc.d/rc.inet1.conf, áp dụng bằng /etc/rc.d/rc.inet1 restart")
	}
	if s.Tools["netctl"] && s.Tools["netctl-profiles"] {
		add("netctl (Arch): profile trong /etc/netctl, áp dụng bằng netctl restart <profile>")
	}
	if s.Tools["connmanctl"] || s.Tools["run-connmand"] {
		add("ConnMan: sửa bằng connmanctl")
	}
	if hasENI && !s.Tools["ifup"] {
		add("có /etc/network/interfaces nhưng server không có lệnh ifup (thiếu gói ifupdown)")
	}
	if s.ifcfgFiles(icRHELDir) && !s.Tools["network-scripts"] {
		add("có file ifcfg trong " + icRHELDir + " nhưng không có network-scripts, NetworkManager cũng không chạy")
	}
	if s.ifcfgFiles(icSUSEDir) && !s.Tools["wicked"] {
		add("có file ifcfg trong " + icSUSEDir + " nhưng không có wicked")
	}
	if s.Tools["nmcli"] && !s.Tools["nm-active"] {
		add("NetworkManager đã cài nhưng không chạy (systemctl enable --now NetworkManager để dùng)")
	}
	if s.Tools["networkctl"] && !s.Tools["networkd-active"] && len(s.paths(ndEtc)) > 0 {
		add("có file systemd-networkd trong " + ndEtc + " nhưng systemd-networkd không chạy")
	}
	if s.Tools["rc.local-net"] {
		add("lệnh ip/ifconfig trong /etc/rc.local, chạy lúc khởi động: sửa thẳng file đó")
	}
	if s.Tools["run-dhcpcd"] || (s.Tools["dhcpcd"] && len(found) == 0) {
		add("dhcpcd: cấu hình trong /etc/dhcpcd.conf, áp dụng bằng cách khởi động lại dịch vụ dhcpcd")
	}
	if s.Tools["run-dhclient"] || s.Tools["run-udhcpc"] {
		add("một chương trình DHCP (dhclient/udhcpc) đang chạy nhưng không thấy chương trình nào quản lý nó")
	}
	const tail = " Công cụ sửa được: netplan, NetworkManager, systemd-networkd, ifupdown, network-scripts (ifcfg) và wicked."
	if len(found) == 0 {
		return []string{"Chỉ xem được: không nhận ra chương trình quản lý mạng nào trên server (" + os + "), nên bảng dưới là trạng thái hiện tại, không sửa được." + tail}
	}
	notes := []string{"Chỉ xem được: công cụ chưa sửa được cách server (" + os + ") quản lý mạng." + tail}
	for _, f := range found {
		notes = append(notes, "Thấy: "+f+".")
	}
	return notes
}

func (s *Snapshot) useIfcfg(suse bool) {
	ic := readIfcfg(s.Files, s.Info.Links, suse)
	s.icSUSE = suse
	s.Info.Backend, s.Info.BackendName = IfCfg, "network-scripts (ifcfg)"
	if suse {
		s.Info.BackendName = "wicked (ifcfg)"
	}
	s.Info.Ifaces = ic.ifaces()
	s.Info.Notes = append(s.Info.Notes, ic.notes...)
}

func (s *Snapshot) useNetworkd() {
	nd := readNetworkd(s.Files, s.Info.Links, s.systemdVersion())
	s.Info.Backend, s.Info.BackendName = Networkd, "systemd-networkd"
	s.Info.Ifaces = nd.ifaces()
	s.Info.Notes = append(s.Info.Notes, nd.notes...)
}

// systemdVersion is the server's systemd version, 0 when not known.
func (s *Snapshot) systemdVersion() int {
	for t := range s.Tools {
		if v, ok := strings.CutPrefix(t, "systemd-"); ok {
			if n, err := strconv.Atoi(v); err == nil {
				return n
			}
		}
	}
	return 0
}

// paths lists the read files under dir, sorted.
func (s *Snapshot) paths(dir string) []string {
	var out []string
	for p := range s.Files {
		if strings.HasPrefix(p, dir) {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

type ipLink struct {
	Name      string      `json:"ifname"`
	LinkType  string      `json:"link_type"`
	Address   string      `json:"address"`
	OperState string      `json:"operstate"`
	MTU       int         `json:"mtu"`
	Master    string      `json:"master"`
	Flags     []string    `json:"flags"`
	Link      string      `json:"link"`
	LinkInfo  *ipLinkInfo `json:"linkinfo"`
}

type ipLinkInfo struct {
	Kind string         `json:"info_kind"`
	Data map[string]any `json:"info_data"`
}

type ipAddr struct {
	Name  string       `json:"ifname"`
	Addrs []ipAddrInfo `json:"addr_info"`
}

type ipAddrInfo struct {
	Family  string `json:"family"`
	Local   string `json:"local"`
	Prefix  int    `json:"prefixlen"`
	Scope   string `json:"scope"`
	Dynamic bool   `json:"dynamic"`
}

// Names of bridges that container and VM tools make for themselves.
var toolBridgeRE = regexp.MustCompile(`^(docker\d*|br-[0-9a-f]{12}|virbr\d+|cni\d*|lxcbr\d+|lxdbr\d+|podman\d+|cali.*|flannel.*|kube-.*)$`)

func parseLinks(linksJSON, addrsJSON string, phys, wifi map[string]bool) ([]Link, error) {
	var ls []ipLink
	if err := json.Unmarshal([]byte(linksJSON), &ls); err != nil {
		return nil, fmt.Errorf("server không có \"ip -j\" (iproute2 quá cũ?): %s", firstLine(linksJSON))
	}
	var as []ipAddr
	if err := json.Unmarshal([]byte(addrsJSON), &as); err != nil {
		return nil, fmt.Errorf("đọc địa chỉ IP: %s", firstLine(addrsJSON))
	}
	return classify(ls, as, phys, wifi), nil
}

// classify turns what the kernel reports into Links.
func classify(ls []ipLink, as []ipAddr, phys, wifi map[string]bool) []Link {
	addrs := map[string][]string{}
	dyn4, dyn6 := map[string]bool{}, map[string]bool{}
	for _, a := range as {
		for _, ai := range a.Addrs {
			if ai.Scope != "global" {
				continue
			}
			addrs[a.Name] = append(addrs[a.Name], fmt.Sprintf("%s/%d", ai.Local, ai.Prefix))
			if ai.Dynamic && ai.Family == "inet" {
				dyn4[a.Name] = true
			} else if ai.Dynamic {
				dyn6[a.Name] = true
			}
		}
	}
	var out []Link
	for _, l := range ls {
		k := Link{Name: l.Name, MAC: l.Address, State: strings.ToLower(l.OperState), MTU: l.MTU, Master: l.Master, Addrs: addrs[l.Name], DHCP4: dyn4[l.Name], DHCP6: dyn6[l.Name]}
		k.Carrier = containsStr(l.Flags, "LOWER_UP")
		kind := ""
		if l.LinkInfo != nil {
			kind = l.LinkInfo.Kind
		}
		switch {
		case l.LinkType == "loopback":
			k.Kind = Loopback
		case kind == "bond":
			k.Kind = Bond
			k.Detail, _ = l.LinkInfo.Data["mode"].(string)
		case kind == "vlan":
			k.Kind = VLAN
			id, _ := l.LinkInfo.Data["id"].(float64)
			k.Detail = fmt.Sprintf("VLAN %d trên %s", int(id), l.Link)
			k.VLANLink, k.VLANID = l.Link, int(id)
		case kind == "bridge" && toolBridgeRE.MatchString(l.Name):
			k.Kind, k.Detail = Other, "bridge của docker/VM"
		case kind == "bridge":
			k.Kind = Bridge
		case wifi[l.Name]:
			k.Kind = Wifi
		case kind == "dummy":
			k.Kind, k.Detail = Ethernet, "dummy (card ảo)"
		case kind == "" && phys[l.Name]:
			k.Kind = Ethernet
		default:
			k.Kind, k.Detail = Other, kind
		}
		out = append(out, k)
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ifcfgFiles reports whether dir has ifcfg files for more than lo.
func (s *Snapshot) ifcfgFiles(dir string) bool {
	for _, p := range s.paths(dir + "ifcfg-") {
		if p != dir+"ifcfg-lo" {
			return true
		}
	}
	return false
}
