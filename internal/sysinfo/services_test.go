package sysinfo

import (
	"strings"
	"testing"
)

const servicesOut = `@@init
systemd
@@units
cron.service                 loaded    active   running Regular background program processing daemon
● nginx.service              loaded    failed   failed  A high performance web server
× php-fpm.service            loaded    failed   failed  PHP FastCGI
getty@tty1.service           loaded    active   running Getty on tty1
nothere.service              not-found inactive dead    nothere.service
systemd-fsck@dev-disk-by\x2duuid-1.service loaded active exited File System Check
@@files
cron.service                 enabled         enabled
nginx.service                enabled         enabled
php-fpm.service              disabled        enabled
getty@.service               enabled         enabled
redis.service                disabled        enabled
old.service                  masked          enabled
@@end
`

func TestParseServices(t *testing.T) {
	list, err := ParseServices(servicesOut)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range list.Services {
		got = append(got, strings.Join([]string{s.Name, s.Load, s.Active, s.Sub, s.Enabled, s.Description}, "|"))
	}
	want := []string{
		"cron.service|loaded|active|running|enabled|Regular background program processing daemon",
		"getty@tty1.service|loaded|active|running|enabled|Getty on tty1",
		"nginx.service|loaded|failed|failed|enabled|A high performance web server",
		"old.service|masked|inactive|dead|masked|",
		"php-fpm.service|loaded|failed|failed|disabled|PHP FastCGI",
		"redis.service|loaded|inactive|dead|disabled|",
		`systemd-fsck@dev-disk-by\x2duuid-1.service|loaded|active|exited||File System Check`,
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !list.Journal || list.Init != InitSystemd {
		t.Errorf("init %q journal %v", list.Init, list.Journal)
	}
	if _, err := ParseServices("sh: systemctl: not found\n"); err == nil {
		t.Error("a cut-off answer parsed")
	}
}

func TestCheckUnit(t *testing.T) {
	for _, ok := range []string{"nginx.service", "getty@tty1.service", `systemd-fsck@dev-disk-by\x2duuid-1.service`, "a:b_c.d-e.service"} {
		if err := CheckUnit(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "getty@.service", "-x.service", "a b.service", "a'b.service", "a;reboot.service", "$(x).service", ".hidden", "a/b"} {
		if CheckUnit(bad) == nil {
			t.Errorf("%q passed", bad)
		}
	}
}

func TestDetail(t *testing.T) {
	if _, err := DetailScript("x;y.service"); err == nil {
		t.Error("bad name took")
	}
	s, _ := DetailScript(`a\x2db.service`)
	if !strings.HasSuffix(s, "svc_detail 'a\\x2db.service'\n") {
		t.Errorf("script:\n%s", s)
	}
	out := `@@init
systemd
@@show
Id=nginx.service
Description=A high performance web server
LoadState=loaded
ActiveState=active
SubState=running
UnitFileState=enabled
FragmentPath=/usr/lib/systemd/system/nginx.service
MainPID=812
ActiveEnterTimestamp=Mon 2026-12-14 08:00:01 +07
ExecMainStartTimestamp=Mon 2026-12-14 08:00:00 +07
MemoryCurrent=[not set]
TasksCurrent=3
NRestarts=2
Result=success
@@end
# /usr/lib/systemd/system/nginx.service
[Service]
ExecStart=/usr/sbin/nginx
@@end
`
	d, err := ParseDetail(out)
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "nginx.service" || d.Active != "active" || d.Enabled != "enabled" || d.PID != 812 ||
		d.Memory != -1 || d.Tasks != 3 || d.Restarts != 2 || d.Since != "Mon 2026-12-14 08:00:01 +07" ||
		d.Path != "/usr/lib/systemd/system/nginx.service" || d.Result != "success" {
		t.Errorf("detail %+v", d)
	}
	if d.Unit != "# /usr/lib/systemd/system/nginx.service\n[Service]\nExecStart=/usr/sbin/nginx\n@@end" {
		t.Errorf("unit %q", d.Unit)
	}
	if _, err := ParseDetail("sudo: oops\n"); err == nil {
		t.Error("cut-off detail parsed")
	}
}

func TestLogScript(t *testing.T) {
	for _, c := range []struct {
		q    LogQuery
		want string
	}{
		{LogQuery{Unit: "nginx.service"}, "journalctl --no-pager -o short-iso --show-cursor -u 'nginx.service' -n 200"},
		{LogQuery{Unit: "nginx.service", Lines: 1000, Priority: "err", Since: "1h"}, `journalctl --no-pager -o short-iso --show-cursor -u 'nginx.service' -p err -n 1000 --since "1 hour ago"`},
		{LogQuery{Unit: "nginx.service", Since: "boot", Lines: 99999}, "journalctl --no-pager -o short-iso --show-cursor -u 'nginx.service' -n 20000 -b"},
		{LogQuery{Unit: "nginx.service", Cursor: "s=ab12;i=3f;b=cd;m=1a;t=5;x=9", Lines: 5, Since: "1h"}, "journalctl --no-pager -o short-iso --show-cursor -u 'nginx.service' --after-cursor='s=ab12;i=3f;b=cd;m=1a;t=5;x=9'"},
	} {
		s, err := LogScript(c.q)
		if err != nil {
			t.Fatal(err)
		}
		if got := journalCmd(s); got != c.want {
			t.Errorf("%+v:\n%s\nwant\n%s", c.q, got, c.want)
		}
	}
	for _, q := range []LogQuery{
		{Unit: "x y.service"}, {Unit: "a.service", Priority: "debug"}, {Unit: "a.service", Since: "1 hour"},
		{Unit: "a.service", Cursor: "s=1'; reboot; '"},
	} {
		if _, err := LogScript(q); err == nil {
			t.Errorf("%+v took", q)
		}
	}
}

func TestParseLog(t *testing.T) {
	l := ParseLog("2026-12-15T08:00:00+0700 web01 nginx[812]: started\n\n2026-12-15T08:00:01+0700 web01 nginx[812]: ok\n-- cursor: s=ab;i=2\n")
	if len(l.Lines) != 2 || l.Lines[1] != "2026-12-15T08:00:01+0700 web01 nginx[812]: ok" || l.Cursor != "s=ab;i=2" {
		t.Errorf("%+v", l)
	}
	if l := ParseLog("-- No entries --\n"); len(l.Lines) != 0 || l.Cursor != "" {
		t.Errorf("%+v", l)
	}
}

func TestActionScript(t *testing.T) {
	s, err := ActionScript("restart", "nginx.service")
	if err != nil || !strings.HasSuffix(s, "svc_act restart 'nginx.service'") {
		t.Errorf("%q %v", s, err)
	}
	if _, err := ActionScript("mask", "nginx.service"); err == nil {
		t.Error("mask took")
	}
	if _, err := ActionScript("stop", "a b"); err == nil {
		t.Error("bad unit took")
	}
}

// journalCmd is the journalctl command line of a LogScript.
func journalCmd(s string) string {
	i := strings.Index(s, "journalctl ")
	j := strings.Index(s[i:], "; else")
	return s[i : i+j]
}

func TestLogScriptText(t *testing.T) {
	s, err := LogScript(LogQuery{Unit: "nginx", Lines: 500, Priority: "err", Cursor: "o1234"})
	if err != nil || !strings.HasSuffix(s, "else svc_textlog 'nginx' 500 'err' '1234'; fi\n") {
		t.Errorf("%q %v", s[strings.LastIndex(s, "if [ $I"):], err)
	}
	s, _ = LogScript(LogQuery{Unit: "nginx"})
	if !strings.HasSuffix(s, "else svc_textlog 'nginx' 200 '' ''; fi\n") {
		t.Errorf("%q", s[strings.LastIndex(s, "if [ $I"):])
	}
	l := ParseLog("-- source: journal\na\n-- cursor: o99\n")
	if l.Source != "journal" || l.Cursor != "o99" || len(l.Lines) != 1 {
		t.Errorf("%+v", l)
	}
}

// Without systemd the library prints "name state enabled description".
func TestParseServicesNative(t *testing.T) {
	out := "@@init\nopenrc\n@@svc\nnginx\tstarted\tenabled\tNginx http\nsshd\tcrashed\tenabled\t\nbad name\tstarted\tenabled\t\nntpd\tstopped\tdisabled\t\n@@end\n"
	l, err := ParseServices(out)
	if err != nil || l.Init != InitOpenRC || l.Journal || len(l.Services) != 3 {
		t.Fatalf("%+v %v", l, err)
	}
	got := []string{}
	for _, s := range l.Services {
		got = append(got, strings.Join([]string{s.Name, s.Active, s.Sub, s.Enabled, s.Description}, "|"))
	}
	if strings.Join(got, ";") != "nginx|active|running|enabled|Nginx http;ntpd|inactive|dead|disabled|;sshd|failed|crashed|enabled|" {
		t.Errorf("%v", got)
	}
	for _, c := range [][3]string{{"sysv", "lsb0", "active"}, {"sysv", "lsb3", "inactive"}, {"sysv", "lsb1", "failed"}, {"sysv", "unknown", "unknown"},
		{"runit", "run", "active"}, {"runit", "down", "inactive"}, {"runit", "warning", "unknown"}, {"rcd", "running", "active"}, {"rcd", "unknown", "unknown"}} {
		if a, _ := nativeState(c[0], c[1]); a != c[2] {
			t.Errorf("%s %s: %s", c[0], c[1], a)
		}
	}
	if _, err := ParseServices("@@init\nnone\n@@end\n"); err == nil || !strings.Contains(err.Error(), "init") {
		t.Errorf("none: %v", err)
	}
	d, err := ParseDetail("@@init\nsysv\n@@svc\ncron\tlsb0\tenabled\tcron daemon\n@@path\n/etc/init.d/cron\n@@status\ncron is running.\n@@end\n#!/bin/sh\n")
	if err != nil || d.Init != "sysv" || d.Active != "active" || d.Path != "/etc/init.d/cron" || d.Status != "cron is running." || d.Unit != "#!/bin/sh" || d.Memory != -1 {
		t.Errorf("%+v %v", d, err)
	}
	if _, err := ParseDetail("@@init\nsysv\n@@missing\n@@end\n"); err == nil {
		t.Error("missing service parsed")
	}
}
