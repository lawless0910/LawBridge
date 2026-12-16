package sysinfo

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestCheckHost(t *testing.T) {
	for _, ok := range []string{"example.com", "10.0.0.1", "::1", "[fe80::1]", "fe80::1%eth0", "db_1", "a"} {
		if err := CheckHost(ok); err != nil && ok != "fe80::1%eth0" {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-oProxyCommand=x", "a b", "a;b", "$(id)", "a..b", ".a", "x'y", strings.Repeat("a", 260)} {
		if CheckHost(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParsePorts(t *testing.T) {
	p, err := ParsePorts(" 22, 80,443 , 8000-8002")
	if err != nil || len(p) != 6 || p[0] != 22 || p[5] != 8002 {
		t.Fatalf("%v %v", p, err)
	}
	for _, bad := range []string{"", "0", "65536", "a", "10-5", "1-40", "22;id", "-1"} {
		if _, err := ParsePorts(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNetCheckScript(t *testing.T) {
	for _, c := range []NetCheck{
		{Kind: CheckPing, Target: "example.com"},
		{Kind: CheckDNS, Target: "1.1.1.1"},
		{Kind: CheckTCP, Target: "db", Ports: "5432,6379"},
		{Kind: CheckHTTP, URL: "example.com/a?b=c'd"},
		{Kind: CheckTrace, Target: "::1"},
		{Kind: CheckRoute},
		{Kind: CheckRoute, Target: "8.8.8.8"},
		{Kind: CheckListen},
	} {
		s, err := NetCheckScript(c)
		if err != nil {
			t.Errorf("%+v: %v", c, err)
			continue
		}
		if !strings.HasPrefix(s, checkHead) {
			t.Errorf("%s: no head", c.Kind)
		}
	}
	s, _ := NetCheckScript(NetCheck{Kind: CheckHTTP, URL: "example.com/a?b=c'd"})
	if !strings.Contains(s, `u='https://example.com/a?b=c'\''d'`) {
		t.Errorf("url not quoted: %s", s[:200])
	}
	s, _ = NetCheckScript(NetCheck{Kind: CheckTCP, Target: "db", Ports: "8000-8002"})
	if !strings.Contains(s, "ports='8000 8001 8002'") {
		t.Error("ports")
	}
	for _, c := range []NetCheck{
		{Kind: "rm"},
		{Kind: CheckPing},
		{Kind: CheckPing, Target: "-f"},
		{Kind: CheckTCP, Target: "db"},
		{Kind: CheckHTTP, URL: "ftp://x"},
		{Kind: CheckHTTP, URL: "http://a b"},
		{Kind: CheckHTTP, URL: "http://-x"},
		{Kind: CheckRoute, Target: "a;b"},
	} {
		if _, err := NetCheckScript(c); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
}

// TestNetCheckLive runs every check for real (NETCHECK_LIVE=1), in a
// container: GOOS=linux go test -c, then run the binary there.
func TestNetCheckLive(t *testing.T) {
	if os.Getenv("NETCHECK_LIVE") == "" {
		t.Skip("set NETCHECK_LIVE=1 to run the checks on this machine")
	}
	for _, c := range []NetCheck{
		{Kind: CheckPing, Target: "127.0.0.1"},
		{Kind: CheckDNS, Target: "localhost"},
		{Kind: CheckDNS, Target: "127.0.0.1"},
		{Kind: CheckTCP, Target: "127.0.0.1", Ports: os.Getenv("NETCHECK_PORTS")},
		{Kind: CheckTCP, Target: "10.255.255.1", Ports: "81"},
		{Kind: CheckTCP, Target: "example.com", Ports: "443"},
		{Kind: CheckHTTP, URL: os.Getenv("NETCHECK_URL")},
		{Kind: CheckTrace, Target: "127.0.0.1"},
		{Kind: CheckRoute, Target: "127.0.0.1"},
		{Kind: CheckListen},
	} {
		s, err := NetCheckScript(c)
		if err != nil {
			t.Logf("%s: %v", c.Kind, err)
			continue
		}
		out, err := exec.Command("sh", "-c", s).CombinedOutput()
		t.Logf("##### %s %s%s%s -> %v\n%s", c.Kind, c.Target, c.Ports, c.URL, err, out)
	}
}
