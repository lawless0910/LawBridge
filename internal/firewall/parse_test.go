package firewall

import (
	"os"
	"strings"
	"testing"
)

// The testdata files are GatherScript's output, captured in containers:
// ufw on Ubuntu 24.04, firewalld on Oracle Linux 9 (running and stopped),
// nftables on Debian 12, iptables on Alpine 3.20 and CentOS 7.

const sshConn = "10.0.0.5 50000 10.0.0.9 22"

func load(t *testing.T, name string) State {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".out")
	if err != nil {
		t.Fatal(err)
	}
	s, err := Parse(string(b), sshConn)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func findRule(s State, id string) *Rule {
	for i := range s.Rules {
		if s.Rules[i].ID == id {
			return &s.Rules[i]
		}
	}
	return nil
}

func TestParseCut(t *testing.T) {
	if _, err := Parse("@@os\ndebian\n@@tools\n", sshConn); err == nil {
		t.Fatal("a cut-off answer should fail")
	}
}

func TestParseUFW(t *testing.T) {
	s := load(t, "ufw-active")
	if s.Backend != BackendUFW || !s.Enabled || s.Policy != ActDeny {
		t.Fatalf("got %s enabled=%v policy=%s", s.Backend, s.Enabled, s.Policy)
	}
	if s.SSHPort != 22 || s.SSHClient != "10.0.0.5" {
		t.Fatalf("ssh %s:%d", s.SSHClient, s.SSHPort)
	}
	if s.ufwVersion != [2]int{0, 36} {
		t.Fatalf("version %v", s.ufwVersion)
	}
	if len(s.Rules) != 8 {
		t.Fatalf("%d rules", len(s.Rules))
	}
	if r := s.Rules[0]; r.Action != ActDeny || r.Source != "5.6.7.8" || r.ID != "ufw|deny from 5.6.7.8" {
		t.Fatalf("first rule %+v", r)
	}
	r := findRule(s, "ufw|allow from 10.0.0.0/8 to any port 8080 proto tcp comment 'web app'")
	if r == nil || r.Ports != "8080" || r.Proto != "tcp" || r.Source != "10.0.0.0/8" || r.Comment != "web app" {
		t.Fatalf("comment rule %+v", r)
	}
	if r := findRule(s, "ufw|allow 8000:8100/udp"); r == nil || r.Ports != "8000-8100" || r.Proto != "udp" {
		t.Fatalf("range %+v", r)
	}
	if r := findRule(s, "ufw|allow in on eth0 to any port 443 proto tcp"); r == nil || r.Iface != "eth0" {
		t.Fatalf("iface %+v", r)
	}
	if r := findRule(s, "ufw|limit 2222/tcp"); r == nil || r.Action != ActLimit {
		t.Fatalf("limit %+v", r)
	}
	if r := findRule(s, "ufw|allow from 2001:db8::/32"); r == nil || r.Family != "ipv6" {
		t.Fatalf("v6 %+v", r)
	}
	// ufw's own chains are not "another program".
	if len(s.Managed) != 0 {
		t.Fatalf("managed %+v", s.Managed)
	}
	if s.Persist == "" || len(s.Raw) == 0 || s.Raw[0].Title != "ufw status verbose" {
		t.Fatalf("persist %q raw %d", s.Persist, len(s.Raw))
	}
}

func TestParseUFWInactive(t *testing.T) {
	s := load(t, "ufw-inactive")
	if s.Backend != BackendUFW || s.Enabled || s.Policy != ActDeny || len(s.Rules) != 0 {
		t.Fatalf("got %s enabled=%v policy=%s rules=%d", s.Backend, s.Enabled, s.Policy, len(s.Rules))
	}
	if len(s.Notes) == 0 {
		t.Fatal("no note that ufw is off")
	}
}

func TestParseFirewalld(t *testing.T) {
	s := load(t, "firewalld")
	if s.Backend != BackendFirewalld || !s.Enabled || s.Policy != ActReject {
		t.Fatalf("got %s enabled=%v policy=%s", s.Backend, s.Enabled, s.Policy)
	}
	if !s.fwdRunning || s.fwdDefault != "public" || len(s.Zones) != 2 {
		t.Fatalf("running=%v default=%q zones=%+v", s.fwdRunning, s.fwdDefault, s.Zones)
	}
	if r := findRule(s, "fwd|public|service|ssh"); r == nil || r.Ports != "22" || r.Proto != "tcp" {
		t.Fatalf("ssh %+v", r)
	}
	if r := findRule(s, "fwd|public|port|8080/tcp"); r == nil || r.Runtime != "" {
		t.Fatalf("8080 is in both configs: %+v", r)
	}
	if r := findRule(s, "fwd|public|port|8000-8100/udp"); r == nil || r.Runtime != "runtime" || r.Ports != "8000-8100" {
		t.Fatalf("runtime-only port %+v", r)
	}
	if r := findRule(s, `fwd|public|rich|rule family="ipv4" source address="1.2.3.4" drop`); r == nil || r.Action != ActDeny || r.Source != "1.2.3.4" {
		t.Fatalf("rich drop %+v", r)
	}
	r := findRule(s, `fwd|public|rich|rule family="ipv4" source address="10.0.0.0/8" port port="5432" protocol="tcp" accept`)
	if r == nil || r.Runtime != "permanent" || r.Ports != "5432" || r.Action != ActAllow {
		t.Fatalf("permanent rich %+v", r)
	}
	if r := findRule(s, "fwd|trusted|source|192.168.50.0/24"); r == nil || r.Action != ActAllow {
		t.Fatalf("trusted source %+v", r)
	}
	if len(s.fwdSvc["ssh"]) != 1 || s.fwdSvc["ssh"][0] != "22/tcp" {
		t.Fatalf("service ports %v", s.fwdSvc["ssh"])
	}
	if len(s.Managed) != 0 {
		t.Fatalf("firewalld's own table listed as managed: %+v", s.Managed)
	}
}

func TestParseFirewalldStopped(t *testing.T) {
	s := load(t, "firewalld-stopped")
	if s.Backend != BackendFirewalld || s.Enabled || s.fwdRunning {
		t.Fatalf("got %s enabled=%v", s.Backend, s.Enabled)
	}
	if findRule(s, "fwd|public|port|8080/tcp") == nil || findRule(s, "fwd|public|port|8000-8100/udp") != nil {
		t.Fatal("a stopped firewalld shows its permanent config")
	}
	if len(s.Notes) == 0 {
		t.Fatal("no note that firewalld is off")
	}
}

func TestParseNft(t *testing.T) {
	s := load(t, "nft")
	if s.Backend != BackendNft || !s.Enabled || s.Policy != ActDeny {
		t.Fatalf("got %s enabled=%v policy=%s", s.Backend, s.Enabled, s.Policy)
	}
	c := s.nftChain
	if c.Family != "inet" || c.Table != "filter" || c.Name != "input" || c.Policy != "drop" || len(c.Rules) != 9 {
		t.Fatalf("chain %+v", c)
	}
	if r := findRule(s, "nft|inet|filter|input|3"); r == nil || !r.State || r.Action != ActAllow {
		t.Fatalf("established %+v", r)
	}
	if r := findRule(s, "nft|inet|filter|input|6"); r == nil || r.Action != ActDeny || r.Source != "1.2.3.4" || r.Family != "ipv4" {
		t.Fatalf("drop %+v", r)
	}
	if r := findRule(s, "nft|inet|filter|input|8"); r == nil || r.Ports != "80,443" || r.Comment != "web" {
		t.Fatalf("set %+v", r)
	}
	if r := findRule(s, "nft|inet|filter|input|11"); r == nil || r.Iface != "eth0" || r.Ports != "9000" || strings.Contains(r.Text, "packets") {
		t.Fatalf("counter %+v", r)
	}
	if len(s.Managed) != 1 || s.Managed[0].By != "docker" {
		t.Fatalf("managed %+v", s.Managed)
	}
	for _, r := range s.Rules {
		if strings.Contains(r.Where, "ip filter") {
			t.Fatalf("iptables-nft's table read as nftables: %+v", r)
		}
	}
	if !strings.Contains(s.Persist, "/etc/nftables.conf") {
		t.Fatalf("persist %q", s.Persist)
	}
}

func TestParseNone(t *testing.T) {
	s := load(t, "none-debian")
	if s.Backend != BackendNone || s.Enabled || s.Policy != ActAllow || len(s.Rules) != 0 {
		t.Fatalf("got %s enabled=%v policy=%s rules=%d", s.Backend, s.Enabled, s.Policy, len(s.Rules))
	}
	if !s.HasTool("nft") || s.nftMain() != "/etc/nftables.conf" {
		t.Fatal("nft is there")
	}
}

func TestParseIptablesAlpine(t *testing.T) {
	s := load(t, "ipt-alpine")
	if s.Backend != BackendIptables || !s.Enabled || s.Policy != ActDeny {
		t.Fatalf("got %s enabled=%v policy=%s", s.Backend, s.Enabled, s.Policy)
	}
	if !s.iptNft || !s.ipt6 || len(s.iptInput) != 6 || len(s.ipt6Input) != 1 {
		t.Fatalf("nft=%v v6=%v input=%d/%d", s.iptNft, s.ipt6, len(s.iptInput), len(s.ipt6Input))
	}
	if r := findRule(s, "ipt|6|-A INPUT -s 2001:db8::/32 -p tcp -m tcp --dport 5432 -j ACCEPT"); r == nil || r.Source != "2001:db8::/32" || r.Family != "ipv6" {
		t.Fatalf("v6 %+v", r)
	}
	r := findRule(s, `ipt|4|-A INPUT -p tcp -m multiport --dports 80,443 -m comment --comment "web site" -j ACCEPT`)
	if r == nil || r.Ports != "80,443" || r.Comment != "web site" {
		t.Fatalf("multiport %+v", r)
	}
	// A jump to fail2ban's chain is shown, and cannot be deleted here.
	var jump *Rule
	for i := range s.Rules {
		if s.Rules[i].Service == "f2b-sshd" {
			jump = &s.Rules[i]
		}
	}
	if jump == nil || jump.ID != "" || jump.Action != ActOther {
		t.Fatalf("jump %+v", jump)
	}
	if len(s.Managed) != 1 || s.Managed[0].By != "fail2ban" {
		t.Fatalf("managed %+v", s.Managed)
	}
	if v4, v6 := s.iptFiles(); v4 != "/etc/iptables/rules-save" || v6 != "/etc/iptables/rules6-save" {
		t.Fatalf("files %s %s", v4, v6)
	}
}

func TestParseIptablesCentOS7(t *testing.T) {
	s := load(t, "ipt-centos7")
	if s.Backend != BackendIptables || !s.Enabled || s.Policy != ActReject {
		t.Fatalf("got %s enabled=%v policy=%s", s.Backend, s.Enabled, s.Policy)
	}
	if s.iptNft || s.ipt6 {
		t.Fatalf("nft=%v v6=%v", s.iptNft, s.ipt6)
	}
	if r := findRule(s, "ipt|4|-A INPUT -p udp -m udp --dport 8000:8100 -j ACCEPT"); r == nil || r.Ports != "8000-8100" {
		t.Fatalf("range %+v", r)
	}
	if v4, v6 := s.iptFiles(); v4 != "/etc/sysconfig/iptables" || v6 != "/etc/sysconfig/ip6tables" {
		t.Fatalf("files %s %s", v4, v6)
	}
}

func TestVersionIgnoresCounters(t *testing.T) {
	b, _ := os.ReadFile("testdata/nft.out")
	a, _ := Parse(string(b), sshConn)
	c, _ := Parse(strings.Replace(string(b), "packets 0 bytes 0", "packets 912 bytes 77812", 1), sshConn)
	if a.Version != c.Version {
		t.Fatal("counters changed the version")
	}
	d, _ := Parse(strings.Replace(string(b), "tcp dport 22 accept", "tcp dport 23 accept", 1), sshConn)
	if a.Version == d.Version {
		t.Fatal("a rule change kept the version")
	}
}

func TestHelpers(t *testing.T) {
	for _, c := range []struct {
		src, ip string
		want    bool
	}{
		{"", "1.2.3.4", true},
		{"10.0.0.0/8", "10.1.2.3", true},
		{"10.0.0.0/8", "11.1.2.3", false},
		{"1.2.3.4", "1.2.3.4", true},
		{"2001:db8::/32", "2001:db8::5", true},
		{"!1.2.3.4", "1.2.3.4", false},
	} {
		if got := covers(c.src, c.ip); got != c.want {
			t.Errorf("covers(%q,%q)=%v", c.src, c.ip, got)
		}
	}
	for _, c := range []struct {
		ports string
		p     int
		want  bool
	}{
		{"", 22, true}, {"22", 22, true}, {"80,443", 443, true}, {"8000-8100", 8050, true},
		{"8000:8100", 8101, false}, {"2222", 22, false},
	} {
		if got := portIn(c.ports, c.p); got != c.want {
			t.Errorf("portIn(%q,%d)=%v", c.ports, c.p, got)
		}
	}
	w := iptWords(`-A INPUT -m comment --comment "a \"b\" c" -j ACCEPT`)
	if len(w) != 8 || w[5] != `a "b" c` {
		t.Fatalf("words %q", w)
	}
}
