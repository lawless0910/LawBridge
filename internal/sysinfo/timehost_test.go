package sysinfo

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestCheckHostname(t *testing.T) {
	for _, ok := range []string{"web01", "db-2", "a", "node1.corp.example", "X9"} {
		if err := CheckHostname(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-a", "a-", "a_b", "a b", "a..b", ".a", "a.", "$(id)", "a;b", "localhost", "LocalHost.localdomain", strings.Repeat("a", 64)} {
		if CheckHostname(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

const timeHostSample = `@@init
systemd
@@host
web01
@@static
web01
@@pretty
@@fqdn
web01.corp.local
@@hosts
127.0.0.1 localhost
127.0.1.1 web01.corp.local web01
10.0.0.5 db01
@@tz
Asia/Ho_Chi_Minh
@@now
1765900000
2025-12-16 22:46:40 +07 (+0700)
@@timedatectl
               Local time: Tue 2025-12-16 22:46:40 +07
           Universal time: Tue 2025-12-16 15:46:40 UTC
                 RTC time: Tue 2025-12-16 15:46:40
                Time zone: Asia/Ho_Chi_Minh (+07, +0700)
System clock synchronized: yes
              NTP service: active
          RTC in local TZ: no
@@ntp
kind=chrony svc=chronyd running=yes
enabled=enabled
@@servers
/etc/chrony.conf: pool 2.rocky.pool.ntp.org iburst
@@sync
Reference ID    : C0A80001 (192.168.0.1)
Leap status     : Normal
@@pve
@@cloud
cloudinit
@@zones
Asia/Ho_Chi_Minh
UTC
@@tools
hostnamectl
timedatectl
chronyc
@@end
`

func TestParseTimeHost(t *testing.T) {
	th, err := ParseTimeHost(timeHostSample)
	if err != nil {
		t.Fatal(err)
	}
	if th.Init != "systemd" || th.Hostname != "web01" || th.FQDN != "web01.corp.local" || th.Timezone != "Asia/Ho_Chi_Minh" {
		t.Errorf("names: %+v", th)
	}
	if th.Now != 1765900000 || !strings.HasPrefix(th.Local, "2025-12-16") {
		t.Errorf("now: %d %q", th.Now, th.Local)
	}
	if len(th.Hosts) != 1 || !strings.Contains(th.Hosts[0], "127.0.1.1") {
		t.Errorf("hosts: %q", th.Hosts)
	}
	if th.NTPKind != "chrony" || th.NTPService != "chronyd" || !th.NTPRunning || th.NTPEnabled != "enabled" || th.Synced != "yes" {
		t.Errorf("ntp: %+v", th)
	}
	if len(th.Servers) != 1 || th.CloudInit != "cloudinit" || th.PVE || len(th.Zones) != 2 || len(th.Tools) != 3 {
		t.Errorf("rest: %+v", th)
	}
	if _, err := ParseTimeHost("@@host\nx\n"); err == nil {
		t.Error("cut output accepted")
	}
}

// shSyntax checks that a script parses.
func shSyntax(t *testing.T, name, s string) {
	t.Helper()
	if out, err := exec.Command("sh", "-n", "-c", s).CombinedOutput(); err != nil {
		t.Errorf("%s: %v %s\n%s", name, err, out, s)
	}
}

func TestTimeHostScripts(t *testing.T) {
	shSyntax(t, "gather", TimeHostScript)
	th := TimeHost{Hostname: "web01", NTPKind: "chrony", NTPService: "chronyd", NTPRunning: true}

	s, err := SetHostnameScript(&th, "app-02")
	if err != nil || !strings.Contains(s, "n=app-02") || !strings.Contains(s, "web01") {
		t.Errorf("hostname: %v\n%s", err, s)
	}
	shSyntax(t, "hostname", s)
	if _, err := SetHostnameScript(&th, "x;reboot"); err == nil {
		t.Error("bad hostname accepted")
	}
	pve := th
	pve.PVE = true
	if _, err := SetHostnameScript(&pve, "app-02"); err == nil {
		t.Error("renaming a Proxmox node accepted")
	}

	s, err = SetTimezoneScript("America/Argentina/Buenos_Aires")
	if err != nil {
		t.Fatal(err)
	}
	shSyntax(t, "tz", s)
	for _, bad := range []string{"", "../etc/passwd", "Asia/../../x", "a b", "Asia/X;id", "/UTC"} {
		if _, err := SetTimezoneScript(bad); err == nil {
			t.Errorf("zone %q accepted", bad)
		}
	}

	for _, on := range []bool{true, false} {
		s, err = SetNTPScript(&th, on)
		if err != nil {
			t.Fatal(err)
		}
		shSyntax(t, "ntp", s)
	}
	if _, err := SetNTPScript(&TimeHost{}, true); err == nil || !strings.Contains(err.Error(), "chrony") {
		t.Errorf("no NTP service: %v", err)
	}

	for _, kind := range []string{"chrony", "timesyncd", "ntpd", "busybox"} {
		k := th
		k.NTPKind = kind
		for _, list := range [][]string{{"10.0.0.1", "time.corp"}, nil} {
			s, err = SetNTPServersScript(&k, list)
			if err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
			shSyntax(t, "servers "+kind, s)
		}
	}
	if _, err := SetNTPServersScript(&th, []string{"a;b"}); err == nil {
		t.Error("bad server accepted")
	}
	if _, err := SetNTPServersScript(&th, strings.Fields("a b c d e f g h i")); err == nil {
		t.Error("nine servers accepted")
	}
	if _, err := SetNTPServersScript(&TimeHost{}, []string{"a"}); err == nil {
		t.Error("servers without an NTP service accepted")
	}

	s, err = SyncNowScript(&th)
	if err != nil {
		t.Fatal(err)
	}
	shSyntax(t, "sync", s)
	if _, err := SyncNowScript(&TimeHost{NTPKind: "chrony"}); err == nil {
		t.Error("sync with NTP off accepted")
	}

	s, err = SetClockScript(&th, time.Date(2026, 12, 16, 8, 30, 5, 0, time.UTC))
	if err != nil || !strings.Contains(s, "'2026-12-16 08:30:05'") || !strings.Contains(s, "NTP") {
		t.Errorf("clock: %v\n%s", err, s)
	}
	shSyntax(t, "clock", s)
	if _, err := SetClockScript(&th, time.Time{}); err == nil {
		t.Error("zero time accepted")
	}
}

// TestTimeHostLive gathers and changes things for real (TIMEHOST_LIVE=1),
// as root in a throwaway container: GOOS=linux go test -c, then run the
// binary there. TIMEHOST_RENAME=1 also renames the host (needs
// CAP_SYS_ADMIN). The clock is only ever set to now.
func TestTimeHostLive(t *testing.T) {
	if os.Getenv("TIMEHOST_LIVE") == "" {
		t.Skip("set TIMEHOST_LIVE=1 to change this machine")
	}
	gather := func() TimeHost {
		t.Helper()
		out, err := exec.Command("sh", "-c", TimeHostScript).CombinedOutput()
		th, perr := ParseTimeHost(string(out))
		if perr != nil {
			t.Fatalf("%v %v\n%s", err, perr, out)
		}
		return th
	}
	run := func(name, s string, err error) bool {
		t.Helper()
		if err != nil {
			t.Logf("##### %s: refused: %v", name, err)
			return false
		}
		out, err := exec.Command("sh", "-c", s).CombinedOutput()
		t.Logf("##### %s -> %v\n%s", name, err, out)
		return err == nil
	}
	th := gather()
	z := th.Zones
	th.Zones = nil
	t.Logf("state: %+v (%d zones)", th, len(z))
	if len(z) == 0 {
		t.Error("no zones listed")
	}

	if os.Getenv("TIMEHOST_RENAME") != "" {
		s, err := SetHostnameScript(&th, "renamed-01")
		if run("hostname", s, err) {
			if n := gather(); n.Hostname != "renamed-01" || n.Static != "renamed-01" {
				t.Errorf("after rename: %q %q", n.Hostname, n.Static)
			}
			h, _ := os.ReadFile("/etc/hosts")
			t.Logf("/etc/hosts:\n%s", h)
			if !strings.Contains(string(h), "renamed-01") {
				t.Error("/etc/hosts does not name the host")
			}
		}
	}

	s, err := SetTimezoneScript("Asia/Ho_Chi_Minh")
	if run("timezone", s, err) {
		if n := gather(); n.Timezone != "Asia/Ho_Chi_Minh" || !strings.Contains(n.Local, "+0700") {
			t.Errorf("after timezone: %q %q", n.Timezone, n.Local)
		}
	}
	s, err = SetTimezoneScript("Nowhere/Atall")
	if run("bad timezone", s, err) {
		t.Error("a missing zone was set")
	}

	if th.NTPKind != "" {
		before := th.Servers
		s, err = SetNTPServersScript(&th, []string{"10.0.0.123", "time.corp.example"})
		if run("servers", s, err) {
			n := gather()
			if !strings.Contains(strings.Join(n.Servers, "\n"), "10.0.0.123") {
				t.Errorf("servers not set: %q", n.Servers)
			}
			if th.NTPKind == "chrony" || th.NTPKind == "ntpd" {
				for _, l := range n.Servers {
					if strings.Contains(l, "pool ") || (strings.Contains(l, "server ") && !strings.Contains(l, "10.0.0.123") && !strings.Contains(l, "time.corp")) {
						t.Errorf("old server still on: %q", l)
					}
				}
			}
		}
		s, err = SetNTPServersScript(&th, nil)
		if run("servers back", s, err) {
			if n := gather(); strings.Join(n.Servers, "\n") != strings.Join(before, "\n") && th.NTPKind != "busybox" {
				t.Errorf("servers not restored:\n%q\n%q", before, n.Servers)
			}
		}
		s, err = SetNTPScript(&th, !th.NTPRunning)
		run("ntp toggle", s, err)
		t.Logf("after toggle: running=%v", gather().NTPRunning)
		s, err = SetNTPScript(&th, th.NTPRunning)
		run("ntp back", s, err)
		s, err = SyncNowScript(&th)
		run("sync now", s, err)
	}
	s, err = SetClockScript(&th, time.Now())
	run("clock", s, err)
}
