package firewall

import (
	"strings"
	"testing"
)

func plan(t *testing.T, s State, c Change) Plan {
	t.Helper()
	p, err := s.Plan(c)
	if err != nil {
		t.Fatalf("%+v: %v", c, err)
	}
	return p
}

func refused(t *testing.T, s State, c Change, why string) {
	t.Helper()
	if _, err := s.Plan(c); err == nil || !strings.Contains(err.Error(), why) {
		t.Fatalf("%+v: want %q, got %v", c, why, err)
	}
}

func cmds(p Plan) string { return strings.Join(p.Commands, "\n") }

func TestNormalize(t *testing.T) {
	bad := []Change{
		{Op: "rm -rf"},
		{Op: OpAllowPort},
		{Op: OpAllowPort, Ports: "0"},
		{Op: OpAllowPort, Ports: "70000"},
		{Op: OpAllowPort, Ports: "90-80"},
		{Op: OpAllowPort, Ports: "22;id"},
		{Op: OpAllowPort, Ports: "22", Proto: "icmp"},
		{Op: OpAllowSource},
		{Op: OpAllowSource, Source: "1.2.3.4; reboot"},
		{Op: OpAllowSource, Source: "example.com"},
		{Op: OpAllowPort, Ports: "22", Comment: `x" accept; drop "`},
		{Op: OpAllowPort, Ports: "22", Comment: "it's"},
		{Op: OpAllowPort, Ports: "22", Comment: strings.Repeat("a", 65)},
		{Op: OpPolicy, Policy: "drop all"},
		{Op: OpDelete},
	}
	for _, c := range bad {
		if err := c.normalize(); err == nil {
			t.Errorf("%+v passed", c)
		}
	}
	c := Change{Op: OpAllowSource, Source: "10.1.2.3/8", Ports: "8000:8100"}
	if err := c.normalize(); err != nil || c.Source != "10.0.0.0/8" || c.Ports != "8000-8100" || c.Proto != "tcp" {
		t.Fatalf("%+v %v", c, err)
	}
	c = Change{Op: OpDenySource, Source: "2001:DB8::1/128"}
	if err := c.normalize(); err != nil || c.Source != "2001:db8::1" || c.family() != "ipv6" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestQuote(t *testing.T) {
	for in, want := range map[string]string{
		"22/tcp": "22/tcp", "a b": "'a b'", "it's": `'it'\''s'`, "": "''", "$(id)": "'$(id)'",
	} {
		if got := q(in); got != want {
			t.Errorf("q(%q)=%s want %s", in, got, want)
		}
	}
}

func TestPlanUFW(t *testing.T) {
	s := load(t, "ufw-active")
	p := plan(t, s, Change{Op: OpAllowPort, Ports: "8443", Comment: "admin panel"})
	if cmds(p) != "ufw allow 8443/tcp comment 'admin panel'" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpAllowSource, Source: "203.0.113.0/24", Ports: "5000-5010", Proto: "udp"})
	if cmds(p) != "ufw allow from 203.0.113.0/24 to any port 5000:5010 proto udp" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDenySource, Source: "198.51.100.7"})
	if cmds(p) != "ufw prepend deny from 198.51.100.7" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDelete, Rule: "ufw|allow from 10.0.0.0/8 to any port 8080 proto tcp comment 'web app'"})
	if cmds(p) != "ufw delete allow from 10.0.0.0/8 to any port 8080 proto tcp comment 'web app'" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpPolicy, Policy: ActReject})
	if cmds(p) != "ufw default reject incoming" {
		t.Fatal(cmds(p))
	}
	plan(t, s, Change{Op: OpDisable})
	refused(t, s, Change{Op: OpEnable}, "đã bật")

	// The connection's own address, its port, or the only rule letting
	// it in.
	refused(t, s, Change{Op: OpDenySource, Source: "10.0.0.0/8"}, "SSH")
	refused(t, s, Change{Op: OpDenyPort, Ports: "22"}, "SSH")
	refused(t, s, Change{Op: OpDenyPort, Ports: "20-30"}, "SSH")
	plan(t, s, Change{Op: OpDenyPort, Ports: "22", Proto: "udp"})
	plan(t, s, Change{Op: OpDenySource, Source: "10.0.0.6"})
	refused(t, s, Change{Op: OpDelete, Rule: "ufw|allow 22/tcp"}, "SSH")
	refused(t, s, Change{Op: OpDelete, Rule: "ufw|allow 1/tcp"}, "không tìm thấy")
	// The client's v4 address is not in an IPv6 range.
	plan(t, s, Change{Op: OpDenySource, Source: "::/0"})
}

func TestPlanUFWEnable(t *testing.T) {
	s := load(t, "ufw-inactive")
	p := plan(t, s, Change{Op: OpEnable})
	if cmds(p) != "ufw allow 22/tcp comment 'SSH'\nufw --force enable" {
		t.Fatal(cmds(p))
	}
	s.SSHPort = 2222
	p = plan(t, s, Change{Op: OpEnable})
	if !strings.HasPrefix(cmds(p), "ufw allow 2222/tcp") {
		t.Fatal(cmds(p))
	}
	// Off: nothing filters, so nothing is refused but turning it on.
	plan(t, s, Change{Op: OpDenySource, Source: "10.0.0.5"})
}

func TestPlanFirewalld(t *testing.T) {
	s := load(t, "firewalld")
	p := plan(t, s, Change{Op: OpAllowPort, Ports: "8443"})
	if cmds(p) != "firewall-cmd --zone=public --add-port=8443/tcp\nfirewall-cmd --permanent --zone=public --add-port=8443/tcp" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDenySource, Source: "198.51.100.0/24", Ports: "80"})
	want := `firewall-cmd --zone=public --add-rich-rule='rule family="ipv4" source address="198.51.100.0/24" port port="80" protocol="tcp" drop'`
	if p.Commands[0] != want || len(p.Commands) != 2 {
		t.Fatal(cmds(p))
	}
	// Only in runtime: removed from runtime only.
	p = plan(t, s, Change{Op: OpDelete, Rule: "fwd|public|port|8000-8100/udp"})
	if cmds(p) != "firewall-cmd --zone=public --remove-port=8000-8100/udp" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDelete, Rule: `fwd|public|rich|rule family="ipv4" source address="10.0.0.0/8" port port="5432" protocol="tcp" accept`})
	if cmds(p) != `firewall-cmd --permanent --zone=public --remove-rich-rule='rule family="ipv4" source address="10.0.0.0/8" port port="5432" protocol="tcp" accept'` {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpPolicy, Policy: ActDeny})
	if cmds(p) != "firewall-cmd --permanent --zone=public --set-target=DROP\nfirewall-cmd --reload" || len(p.Notes) == 0 {
		t.Fatal(cmds(p), p.Notes)
	}
	refused(t, s, Change{Op: OpDelete, Rule: "fwd|public|service|ssh"}, "SSH")
	refused(t, s, Change{Op: OpDenySource, Source: "10.0.0.5"}, "SSH")
	refused(t, s, Change{Op: OpAllowPort, Ports: "80", Zone: "nosuch"}, "zone")
	refused(t, s, Change{Op: OpAllowPort, Ports: "80", Zone: "a;b"}, "zone")
	plan(t, s, Change{Op: OpAllowPort, Ports: "80", Zone: "trusted"})

	// A client in a trusted source zone is let in whatever the default
	// zone says.
	s.SSHClient = "192.168.50.10"
	plan(t, s, Change{Op: OpDelete, Rule: "fwd|public|service|ssh"})
	// Out of the trusted zone, public still lets SSH in.
	plan(t, s, Change{Op: OpDelete, Rule: "fwd|trusted|source|192.168.50.0/24"})
}

func TestPlanFirewalldStopped(t *testing.T) {
	s := load(t, "firewalld-stopped")
	p := plan(t, s, Change{Op: OpAllowPort, Ports: "8443"})
	if cmds(p) != "firewall-offline-cmd --zone=public --add-port=8443/tcp" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDelete, Rule: "fwd|public|service|cockpit"})
	if cmds(p) != "firewall-offline-cmd --zone=public --remove-service-from-zone=cockpit" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpEnable})
	if cmds(p) != "systemctl enable --now firewalld" {
		t.Fatal(cmds(p)) // ssh is in the zone already
	}
	s.SSHPort = 2222
	p = plan(t, s, Change{Op: OpEnable})
	if cmds(p) != "firewall-offline-cmd --zone=public --add-port=2222/tcp\nsystemctl enable --now firewalld" {
		t.Fatal(cmds(p))
	}
}

func TestPlanNft(t *testing.T) {
	s := load(t, "nft")
	p := plan(t, s, Change{Op: OpAllowPort, Ports: "8443", Comment: "admin"})
	if p.Commands[0] != `nft 'add rule inet filter input tcp dport 8443 accept comment "admin"'` {
		t.Fatal(cmds(p))
	}
	if len(p.Commands) != 1 || !strings.Contains(p.Save[0], "/etc/nftables.d/zz-inet-filter.nft") || !strings.Contains(p.Save[0], "/etc/nftables.conf") {
		t.Fatal(p.Save)
	}
	p = plan(t, s, Change{Op: OpDenySource, Source: "2001:db8:5::/48"})
	if p.Commands[0] != "nft 'insert rule inet filter input ip6 saddr 2001:db8:5::/48 drop'" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDelete, Rule: "nft|inet|filter|input|9"})
	if p.Commands[0] != "nft 'delete rule inet filter input handle 9'" {
		t.Fatal(cmds(p))
	}
	refused(t, s, Change{Op: OpDelete, Rule: "nft|inet|filter|input|5"}, "SSH")
	refused(t, s, Change{Op: OpPolicy, Policy: ActReject}, "accept hoặc drop")
	p = plan(t, s, Change{Op: OpPolicy, Policy: ActAllow})
	if p.Commands[0] != "nft 'chain inet filter input { policy accept; }'" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpDisable})
	if p.Commands[0] != "nft 'chain inet filter input { policy accept; }'" || len(p.Notes) == 0 {
		t.Fatal(cmds(p))
	}
}

func TestPlanNftNone(t *testing.T) {
	s := load(t, "none-debian")
	p := plan(t, s, Change{Op: OpEnable})
	want := []string{
		"nft 'add table inet host_filter'",
		"nft 'add chain inet host_filter input { type filter hook input priority 0; policy accept; }'",
		"nft 'insert rule inet host_filter input tcp dport 22 accept'",
		"nft 'insert rule inet host_filter input meta l4proto { icmp, ipv6-icmp } accept'",
		`nft 'insert rule inet host_filter input iif "lo" accept'`,
		"nft 'insert rule inet host_filter input ct state established,related accept'",
		"nft 'chain inet host_filter input { policy drop; }'",
	}
	if cmds(p) != strings.Join(want, "\n") || len(p.Save) != 1 {
		t.Fatal(cmds(p))
	}
	for _, c := range p.Commands {
		if lc := strings.ToLower(c); strings.Contains(lc, "lawops") || strings.Contains(lc, "lawbridge") {
			t.Fatal("the app's name on a server")
		}
	}
	p = plan(t, s, Change{Op: OpAllowPort, Ports: "80"})
	if p.Commands[2] != "nft 'add rule inet host_filter input tcp dport 80 accept'" {
		t.Fatal(cmds(p))
	}
}

func TestPlanIptables(t *testing.T) {
	s := load(t, "ipt-centos7")
	// Before RHEL's final REJECT.
	p := plan(t, s, Change{Op: OpAllowPort, Ports: "8443", Comment: "admin panel"})
	if p.Commands[0] != "iptables -I INPUT 9 -p tcp -m tcp --dport 8443 -m comment --comment 'admin panel' -j ACCEPT" {
		t.Fatal(cmds(p))
	}
	if len(p.Commands) != 1 || len(p.Save) != 1 || !strings.Contains(p.Save[0], "iptables-save | grep -Ev") || !strings.HasSuffix(p.Save[0], "/etc/sysconfig/iptables") {
		t.Fatal(cmds(p)) // no working ip6tables here
	}
	p = plan(t, s, Change{Op: OpDenySource, Source: "198.51.100.7"})
	if p.Commands[0] != "iptables -I INPUT 1 -s 198.51.100.7 -j DROP" {
		t.Fatal(cmds(p))
	}
	refused(t, s, Change{Op: OpDenySource, Source: "2001:db8::1"}, "ip6tables")
	p = plan(t, s, Change{Op: OpDelete, Rule: `ipt|4|-A INPUT -p tcp -m multiport --dports 80,443 -m comment --comment "web site" -j ACCEPT`})
	if p.Commands[0] != "iptables -D INPUT -p tcp -m multiport --dports 80,443 -m comment --comment 'web site' -j ACCEPT" {
		t.Fatal(cmds(p))
	}
	refused(t, s, Change{Op: OpDelete, Rule: "ipt|4|-A INPUT -p tcp -m state --state NEW -m tcp --dport 22 -j ACCEPT"}, "SSH")
	p = plan(t, s, Change{Op: OpPolicy, Policy: ActAllow})
	if p.Commands[0] != "iptables -P INPUT ACCEPT" || p.Commands[1] != "iptables -D INPUT -j REJECT --reject-with icmp-host-prohibited" {
		t.Fatal(cmds(p))
	}
	p = plan(t, s, Change{Op: OpPolicy, Policy: ActDeny})
	if p.Commands[0] != "iptables -P INPUT DROP" {
		t.Fatal(cmds(p)) // replies, lo, icmp and ssh are there already
	}

	s = load(t, "ipt-alpine")
	p = plan(t, s, Change{Op: OpAllowPort, Ports: "80"})
	if p.Commands[0] != "iptables -A INPUT -p tcp -m tcp --dport 80 -j ACCEPT" || p.Commands[1] != "ip6tables -A INPUT -p tcp -m tcp --dport 80 -j ACCEPT" {
		t.Fatal(cmds(p))
	}
	if !strings.HasSuffix(p.Save[0], "/etc/iptables/rules-save") || !strings.HasSuffix(p.Save[1], "/etc/iptables/rules6-save") {
		t.Fatal(cmds(p))
	}
	refused(t, s, Change{Op: OpDelete, Rule: "ipt|4|-A INPUT -p tcp -m tcp --dport 22 -j ACCEPT"}, "SSH")
	refused(t, s, Change{Op: OpDelete, Rule: "ipt|4|-A INPUT -j ACCEPT; reboot"}, "không tìm thấy")
}

func TestScript(t *testing.T) {
	p := Plan{Commands: []string{"ufw allow 80/tcp", "ufw delete allow from 1.2.3.4 comment 'x y'"}}
	sc := p.Script()
	if !strings.Contains(sc, `printf '%s\n' '$ ufw delete allow from 1.2.3.4 comment '\''x y'\'''`) ||
		!strings.Contains(sc, "ufw allow 80/tcp || { rc=$?; echo \"@@failed $rc\"; exit $rc; }") ||
		!strings.HasSuffix(sc, "echo @@done\n") {
		t.Fatal(sc)
	}
}
