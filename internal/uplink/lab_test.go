//go:build lab

package uplink

// TestLab runs the real guard on a disposable Linux VM through the
// acceptance scenarios of spec section 14: it installs the guard, runs
// sessions, ends them in the ways the spec lists, checks after each one
// that the server is exactly as it was, and removes the guard at the end.
// It changes the VM and, with LAWBRIDGE_LAB_REBOOT=1, reboots it: never
// point it at a real server.
//
//	LAWBRIDGE_LAB=user@host[:port]  the VM
//	LAWBRIDGE_LAB_SUDO_PASSWORD     that user's sudo password, read from the
//	                                environment only (install, root checks)
//	LAWBRIDGE_LAB_KEY               default testenv/id_ed25519
//	LAWBRIDGE_LAB_KNOWN_HOSTS       default testenv/known_hosts (pinned key)
//	LAWBRIDGE_LAB_REBOOT=1          also reboot the VM in the middle of sessions
//
//	go test -tags lab -run TestLab -v -timeout 60m ./internal/uplink

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/config"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

func TestLab(t *testing.T) {
	l := newLabVM(t)
	ctx := context.Background()

	if g, err := Check(ctx, l.admin); err != nil {
		t.Fatal(err)
	} else if g.Present {
		t.Log("the guard is still installed from an earlier run; removing it first")
		if err := Uninstall(ctx, l.admin, l.password()); err != nil {
			t.Fatal(err)
		}
	}
	pristine := l.snapshot(t)
	l.noInternet(t, "before the guard is installed")

	if !t.Run("install", l.testInstall) {
		t.FailNow()
	}
	baseline := l.snapshot(t)

	scenarios := []labScenario{
		{"session", l.testSession},
		{"dnf and podman", l.testDnfPodman},
		{"bad handshakes", l.testBadHandshakes},
		{"connection dropped", l.testConnectionDropped},
		{"network outage", l.testOutage},
		{"guard killed", l.testGuardKilled},
		{"unit stopped", l.testUnitStopped},
		{"stop while dropping", l.testStopWhileDropping},
		{"ttl", l.testTTL},
		{"idle", l.testIdle},
		{"wrong token", l.testWrongToken},
		{"tampered guard", l.testTamperedGuard},
	}
	if os.Getenv("LAWBRIDGE_LAB_REBOOT") == "1" {
		scenarios = append(scenarios,
			labScenario{"reboot", func(t *testing.T) { l.testReboot(t, false) }},
			labScenario{"crash", func(t *testing.T) { l.testReboot(t, true) }})
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			sc.run(t)
			l.waitClean(t, 30*time.Second)
			l.sameAs(t, baseline, "after "+sc.name)
		})
	}

	t.Run("uninstall", func(t *testing.T) {
		l.waitClean(t, time.Minute)
		if err := Uninstall(ctx, l.admin, l.password()); err != nil {
			t.Fatal(err)
		}
		if g, err := Check(ctx, l.admin); err != nil || g.Present {
			t.Fatalf("after uninstall: %+v %v", g, err)
		}
		l.sameAs(t, pristine, "after uninstall")
	})
	l.noInternet(t, "after the guard is removed")
}

// --- scenarios -----------------------------------------------------------------

// labScenario ends a session in one way; afterwards the server must be
// clean and exactly as before.
type labScenario struct {
	name string
	run  func(*testing.T)
}

func (l *labVM) testInstall(t *testing.T) {
	ctx := context.Background()
	if err := Install(ctx, l.admin, l.cfg.Target.User, l.password()); err != nil {
		t.Fatalf("install: %v", err)
	}
	g, err := Check(ctx, l.admin)
	if err != nil || !g.Usable() {
		t.Fatalf("check after install: %+v %v", g, err)
	}
	if g.OSRelease == "" {
		t.Error("no os-release")
	}
	// Exactly the three guard commands, without a password (spec 8.1).
	out := l.root(t, "cat /etc/sudoers.d/lawbridge; stat -c '%a %U:%G %n' /etc/sudoers.d/lawbridge "+guardPath)
	rule := l.cfg.Target.User + " ALL=(root) NOPASSWD: " + guardPath + " start, " + guardPath + " status, " + guardPath + " sweep"
	if !strings.Contains(out, rule) || !strings.Contains(out, "440 root:root /etc/sudoers.d/lawbridge") ||
		!strings.Contains(out, "755 root:root "+guardPath) {
		t.Errorf("sudoers and guard:\n%s", out)
	}
	if got := strings.TrimSpace(l.sh(t, "systemctl is-enabled lawbridge-sweep.service")); got != "enabled" {
		t.Errorf("boot sweep unit is %q", got)
	}
	if st, err := GuardStatus(ctx, l.admin); err != nil || !st.Clean || st.Session != "" {
		t.Errorf("status: %+v %v", st, err)
	}
}

// testSession: apt and curl work through the proxy, only for allowed names,
// only for allowed users, and the token shows up nowhere (spec 14.3, 14.4).
func (l *labVM) testSession(t *testing.T) {
	c := l.dial(t, nil)
	s, lg := l.start(t, c, nil)
	if s.Ready.Mode != "systemd" || s.Ready.Distro == "" {
		t.Errorf("ready: %+v", s.Ready)
	}
	for _, m := range []string{"firewall", "shell", "apt"} {
		if !slices.Contains(s.Ready.Applied, m) {
			t.Errorf("%s not applied: %+v", m, s.Ready)
		}
	}
	port := strconv.Itoa(s.Port)

	// The lab user reads its own settings (0400); nobody else can.
	env := l.sh(t, "cat /run/lawbridge/env.$(id -u)")
	m := regexp.MustCompile(`https_proxy='http://lawbridge:([A-Za-z0-9]{32})@127\.0\.0\.1:(\d+)'`).FindStringSubmatch(env)
	if m == nil || m[2] != port {
		t.Fatalf("env file:\n%s", env)
	}
	token := m[1]
	if !strings.Contains(env, "no_proxy='localhost,127.0.0.1,::1") {
		t.Errorf("no_proxy does not start with loopback:\n%s", env)
	}
	out := l.root(t, "stat -c '%a %U:%G %n' /run/lawbridge/env.* "+aptFile+" "+profileFile+
		"; runuser -u nobody -- cat /run/lawbridge/env."+l.uid(t)+" 2>&1; echo rc=$?")
	for _, want := range []string{"400 " + l.cfg.Target.User + ":", "400 root:root /run/lawbridge/env.0",
		"600 root:root " + aptFile, "644 root:root " + profileFile, "Permission denied", "rc=1"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}

	// Spec 15: apt without sudo while the file with the token is 0600.
	t.Logf("apt-cache policy without sudo during the session:\n%s",
		l.sh(t, "apt-cache policy 2>&1 | head -n 3; echo rc=${PIPESTATUS[0]}"))

	// apt through the proxy, as root (apt drops to _apt for downloads).
	out = l.root(t, "apt-get update 2>&1; echo rc=$?")
	if !strings.Contains(out, "rc=0") || strings.Contains(out, "Err:") || strings.Contains(out, "Failed to fetch") {
		t.Errorf("apt-get update through the proxy:\n%s", out)
	} else {
		t.Logf("apt-get update:\n%s", lastLines(out, 6))
	}

	// New login shells have the proxy settings.
	for _, c := range []struct{ name, args, want string }{
		{"allowed, http", "http://security.ubuntu.com/ubuntu/dists/$(. /etc/os-release; echo $VERSION_CODENAME)-security/InRelease", "000 200 rc=0"},
		{"allowed, https tunnel", "https://security.ubuntu.com/ubuntu/", "200 "},
		{"not allowed", "https://example.com/", "403 000 "},
		{"port 22", "https://archive.ubuntu.com:22/", "403 000 "},
		{"private address", "https://" + privateName + "/", "403 000 "},
		{"private address, http", "http://" + privateName + "/", "000 403 rc=0"},
		{"wrong token", "-x http://lawbridge:wrongwrongwrong@127.0.0.1:" + port + " http://archive.ubuntu.com/ubuntu/", "000 407 rc=0"},
	} {
		if got := l.curl(t, c.args); !strings.HasPrefix(got, c.want) {
			t.Errorf("%s: curl %s = %q, want %q", c.name, c.args, got, c.want)
		}
	}

	// Other local users are stopped by the firewall, before any token check.
	probe := "curl -sS -m 10 -o /dev/null -w '%{http_code}' -x http://127.0.0.1:" + port + " http://archive.ubuntu.com/ubuntu/ 2>&1; echo \" rc=$?\""
	if got := l.sh(t, probe); !strings.Contains(got, "407") {
		t.Errorf("the lab user should reach the proxy (407 without a token): %q", got)
	}
	if got := l.root(t, "runuser -u nobody -- sh -c "+shellQuote(probe)); !strings.Contains(got, "rc=7") {
		t.Errorf("another user reached the proxy: %q", got)
	}

	// The token is nowhere to be seen (spec 10, 14.4).
	for name, cmd := range map[string]string{
		"ps":             "ps -eo user,args",
		"systemctl show": "systemctl show lawbridge-session.service",
		"transient unit": "cat /run/systemd/transient/lawbridge-session.service",
		"profile.d":      "cat " + profileFile,
		"run folder":     "ls -la /run/lawbridge",
	} {
		if out, _ := l.try(l.admin, cmd, ""); strings.Contains(out, token) {
			t.Errorf("the token shows in %s", name)
		}
	}
	if strings.Contains(l.root(t, "journalctl -b --since=-30min -o cat --no-pager"), token) {
		t.Error("the token is in the journal")
	}
	if strings.Contains(lg.text(), token) {
		t.Error("the token is in the app's audit log or guard messages")
	}

	// One session per server.
	_, err := Start(context.Background(), l.admin, l.options(&labLog{}))
	var ge *GuardError
	if !errors.As(err, &ge) || ge.Code != "busy" {
		t.Errorf("second session: %v", err)
	}
	if st, err := GuardStatus(context.Background(), l.admin); err != nil || !strings.Contains(st.Session, s.ID) {
		t.Errorf("status during the session: %+v %v", st, err)
	}

	// The firewall comes back when someone removes it (spec 8.7).
	l.root(t, "nft delete table inet lawbridge")
	t0 := time.Now()
	for !strings.Contains(l.root(t, "nft list table inet lawbridge >/dev/null 2>&1 && echo back || true"), "back") {
		if time.Since(t0) > 40*time.Second {
			t.Fatal("the firewall was not set up again")
		}
		time.Sleep(time.Second)
	}
	t.Logf("firewall back after %v", time.Since(t0).Round(time.Second))
	if time.Since(t0) > 30*time.Second {
		t.Errorf("firewall took %v to come back; the spec says 30s", time.Since(t0))
	}
	if got := l.root(t, "runuser -u nobody -- sh -c "+shellQuote(probe)); !strings.Contains(got, "rc=7") {
		t.Errorf("another user reached the proxy after the firewall came back: %q", got)
	}

	r := s.Stop()
	if r.Reason != "stop" || !r.OK() {
		t.Errorf("stop: %+v", r)
	}
	l.portClosed(t, s.Port)
	l.noInternet(t, "after stop")
}

// testBadHandshakes: hostile input is refused before anything changes.
// labDnfSetup gives the Ubuntu lab VM what the dnf and podman modules look
// for: a dnf.conf (without a final line end, which must survive), repos on
// an internal and an external host and one with its own proxy, and stubs
// for the dnf and podman commands. labDnfTeardown removes it all.
const labDnfSetup = `set -e
for p in /etc/dnf /etc/yum.repos.d /etc/containers /usr/local/bin/dnf /usr/local/bin/podman; do
	if [ -e "$p" ]; then echo "$p exists: not a lab VM for this test"; exit 3; fi
done
mkdir -m 0755 /etc/dnf /etc/yum.repos.d /etc/containers
printf '[main]\ngpgcheck=1\ninstallonly_limit=3\nbest=True' >/etc/dnf/dnf.conf
chmod 0644 /etc/dnf/dnf.conf
cat >/etc/yum.repos.d/lab.repo <<'EOF'
[internal]
name=Internal
baseurl=http://10.20.30.40/el9/
[external]
name=External
baseurl=https://dl.rockylinux.org/pub/rocky/9/BaseOS/x86_64/os/
[pinned]
baseurl=http://repo/x
proxy=http://other:3128
EOF
chmod 0644 /etc/yum.repos.d/lab.repo
printf '#!/bin/sh\nexit 0\n' >/usr/local/bin/dnf
printf '#!/bin/sh\necho "podman version 4.9.3"\n' >/usr/local/bin/podman
chmod 0755 /usr/local/bin/dnf /usr/local/bin/podman
`

const labDnfTeardown = `rm -rf /etc/dnf /etc/yum.repos.d /etc/containers /usr/local/bin/dnf /usr/local/bin/podman`

func (l *labVM) testDnfPodman(t *testing.T) {
	l.root(t, labDnfSetup)
	defer l.root(t, labDnfTeardown)
	before := l.snapshot(t)
	original := l.root(t, "od -c /etc/dnf/dnf.conf; cat /etc/yum.repos.d/lab.repo")

	c := l.dial(t, nil)
	s, lg := l.start(t, c, func(o *Options) { o.Apply = []string{"shell", "apt", "dnf", "podman"} })
	for _, m := range []string{"firewall", "shell", "apt", "dnf", "podman"} {
		if !slices.Contains(s.Ready.Applied, m) {
			t.Errorf("%s not applied: %+v", m, s.Ready)
		}
	}
	sid := s.ID
	out := l.root(t, "stat -c '%a %U:%G %n' /etc/dnf/dnf.conf /etc/yum.repos.d/lab.repo /etc/containers/containers.conf.d "+
		"/etc/containers/containers.conf.d/99-lawbridge.conf; echo ---; cat /etc/dnf/dnf.conf; echo; echo ---; "+
		"cat /etc/yum.repos.d/lab.repo; echo ---; cat /etc/containers/containers.conf.d/99-lawbridge.conf; echo ---; "+
		"ls /var/lib/lawbridge/backup/"+sid)
	port := strconv.Itoa(s.Port)
	for _, want := range []string{
		"600 root:root /etc/dnf/dnf.conf", // the token is in it
		"644 root:root /etc/yum.repos.d/lab.repo",
		"755 root:root /etc/containers/containers.conf.d",
		"600 root:root /etc/containers/containers.conf.d/99-lawbridge.conf",
		"[main]\n# BEGIN lawbridge " + sid + "\nproxy=http://127.0.0.1:" + port + "\nproxy_username=lawbridge\nproxy_password=",
		"proxy_auth_method=basic\n# END lawbridge " + sid + "\ngpgcheck=1\ninstallonly_limit=3\nbest=True\n",
		"[internal]\n# BEGIN lawbridge " + sid + "\nproxy=\n# END lawbridge " + sid + "\nname=Internal",
		"[external]\nname=External",
		"[pinned]\nbaseurl=http://repo/x\nproxy=http://other:3128",
		"[containers]\nhttp_proxy = false",
		`env = ["HTTP_PROXY=http://lawbridge:`,
		"etc_dnf_dnf.conf\netc_yum.repos.d_lab.repo",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	for _, want := range []string{"WARN dnf dnf without sudo", "WARN podman podman without sudo"} {
		if !strings.Contains(lg.text(), want) {
			t.Errorf("no %q in the session log", want)
		}
	}
	if r := s.Stop(); !r.OK() {
		t.Fatalf("stop: %+v\n%s", r, lg.text())
	}
	l.waitClean(t, 30*time.Second)
	if got := l.root(t, "od -c /etc/dnf/dnf.conf; cat /etc/yum.repos.d/lab.repo"); got != original {
		t.Errorf("not the same bytes after the session:\n%s", lineDiff(original, got))
	}
	l.sameAs(t, before, "after the dnf and podman session")
}

func (l *labVM) testBadHandshakes(t *testing.T) {
	good := []string{"v=1", "session=0123456789abcdef", "port=40000", "token=" + strings.Repeat("A", 32),
		"ttl=600", "apply=shell", "restart_ok=0", "client=192.0.2.1"}
	for _, c := range []struct{ name, from, to string }{
		{"port", "port=40000", "port=1;id"},
		{"apply", "apply=shell", "apply=shell;id"},
		{"10KB line", "client=192.0.2.1", "client=" + strings.Repeat("1", 10<<10)},
	} {
		lines := slices.Clone(good)
		lines[slices.Index(lines, c.from)] = c.to
		out, err := l.try(l.admin, StartCommand, strings.Join(append(lines, "go"), "\n")+"\n")
		if err == nil || !strings.Contains(out, "ERR bad_handshake") || strings.Contains(out, "READY") {
			t.Errorf("%s: %v\n%s", c.name, err, out)
		}
	}
}

// testConnectionDropped: the app dies; its TCP connection just ends.
func (l *labVM) testConnectionDropped(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	c.Close()
	t.Logf("server clean %v after the connection dropped", l.waitClean(t, 60*time.Second))
	labWaitDone(t, s, time.Minute)
	t.Logf("the app saw %+v", s.Result())
	l.portClosed(t, s.Port)
}

// testOutage: no traffic at all for 60 seconds (spec 14.2); the guard must
// revert on its own after missing heartbeats. The app's keepalive gives up
// on the connection meanwhile, so it learns nothing more than that.
func (l *labVM) testOutage(t *testing.T) {
	g := newGate()
	c := l.dial(t, func(nc net.Conn) net.Conn { return &gatedConn{Conn: nc, g: g} })
	s, _ := l.start(t, c, nil)
	g.pause()
	t0 := time.Now()
	took := l.waitClean(t, 45*time.Second)
	t.Logf("server clean %v into the outage", took)
	if took < 10*time.Second {
		t.Errorf("reverted after %v, before the heartbeat timeout", took)
	}
	time.Sleep(time.Until(t0.Add(60 * time.Second)))
	g.resume()
	labWaitDone(t, s, 90*time.Second)
	t.Logf("the app saw %+v", s.Result())
}

// testGuardKilled: kill -9 on the guard; the unit's ExecStopPost reverts.
func (l *labVM) testGuardKilled(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	l.root(t, "systemctl kill --kill-whom=main --signal=KILL lawbridge-session.service")
	t.Logf("server clean %v after the kill", l.waitClean(t, 60*time.Second))
	labWaitDone(t, s, time.Minute)
	t.Logf("the app saw %+v", s.Result())
}

// testUnitStopped: "systemctl stop" on the session (as at shutdown); the
// session reverts by itself, before ExecStopPost.
func (l *labVM) testUnitStopped(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	l.root(t, "systemctl stop lawbridge-session.service")
	labWaitDone(t, s, time.Minute)
	t.Logf("the app saw %+v; guard stderr: %q", s.Result(), s.stderr.String())
	log := l.root(t, "journalctl -t lawbridge -o cat --no-pager --since=-2min")
	if !regexp.MustCompile(`session ` + s.ID + ` reverted [1-9]`).MatchString(log) {
		t.Errorf("the session did not revert itself when its unit was stopped:\n%s", log)
	}
}

// testStopWhileDropping: the connection drops and the unit is stopped at
// the same moment, as at shutdown: the stop signal must not cut the
// session's own revert short.
func (l *labVM) testStopWhileDropping(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	c.Close()
	l.root(t, "systemctl stop lawbridge-session.service")
	labWaitDone(t, s, time.Minute)
	log := l.root(t, "journalctl -t lawbridge -o cat --no-pager --since=-2min")
	if !regexp.MustCompile(`session ` + s.ID + ` reverted [1-9]`).MatchString(log) {
		t.Errorf("the session did not finish its own revert:\n%s", log)
	}
}

func (l *labVM) testTTL(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, func(o *Options) { o.TTL = time.Minute })
	labWaitDone(t, s, 2*time.Minute)
	if r := s.Result(); r.Reason != "ttl" || !r.OK() {
		t.Errorf("result %+v", r)
	}
}

func (l *labVM) testIdle(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, func(o *Options) { o.Idle = 20 * time.Second })
	labWaitDone(t, s, time.Minute)
	if r := s.Result(); r.Reason != "idle" || !r.OK() {
		t.Errorf("result %+v", r)
	}
}

// testWrongToken: a process on the server guessing the token ends the
// session after a few tries (spec 14.4).
func (l *labVM) testWrongToken(t *testing.T) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	l.sh(t, "for i in $(seq 12); do curl -s -m 5 -o /dev/null -x http://lawbridge:wrong@127.0.0.1:"+
		strconv.Itoa(s.Port)+" http://archive.ubuntu.com/ubuntu/; done; true")
	labWaitDone(t, s, 30*time.Second)
	if r := s.Result(); r.Reason != "auth_abuse" || !r.OK() {
		t.Errorf("result %+v", r)
	}
}

// testTamperedGuard: one byte changed in the guard makes Check refuse it.
func (l *labVM) testTamperedGuard(t *testing.T) {
	ctx := context.Background()
	l.root(t, "printf '#' >> "+guardPath)
	g, err := Check(ctx, l.admin)
	l.root(t, "truncate -s -1 "+guardPath)
	if err != nil || g.Usable() || g.Problem == "" {
		t.Errorf("tampered guard: %+v %v", g, err)
	}
	if g, err := Check(ctx, l.admin); err != nil || !g.Usable() {
		t.Errorf("restored guard: %+v %v", g, err)
	}
}

// testReboot restarts the VM in the middle of a session. An orderly reboot
// stops the session unit, which reverts; a crash (no unit is stopped) leaves
// the files behind for the boot sweep.
func (l *labVM) testReboot(t *testing.T, crash bool) {
	c := l.dial(t, nil)
	s, _ := l.start(t, c, nil)
	cmd := "systemctl reboot"
	if crash {
		cmd = "sync; systemctl reboot --force --force"
	}
	l.root(t, "systemd-run --quiet --on-active=2 sh -c "+shellQuote(cmd))
	labWaitDone(t, s, 2*time.Minute)
	t.Logf("the app saw %+v", s.Result())
	l.admin.Close()
	time.Sleep(20 * time.Second)
	deadline := time.Now().Add(5 * time.Minute)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		a, err := sshx.Dial(ctx, l.cfg)
		cancel()
		if err == nil {
			l.admin = a
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the VM did not come back: %v", err)
		}
		time.Sleep(5 * time.Second)
	}
	// The guard logs with the tag "lawbridge" (spec 11).
	before := l.sh(t, "journalctl -b -1 -t lawbridge -o cat --no-pager")
	boot := l.sh(t, "systemctl show -p Result lawbridge-sweep.service; journalctl -b -t lawbridge -o cat --no-pager")
	t.Logf("before the reboot:\n%s\nafter:\n%s", lastLines(before, 4), boot)
	if !strings.Contains(boot, "Result=success") {
		t.Error("the boot sweep did not succeed")
	}
	if crash {
		// Nothing stopped the session: the boot sweep undid it.
		if !regexp.MustCompile(`sweep --boot: reverted [1-9][0-9]* change\(s\) of ` + s.ID).MatchString(boot) {
			t.Errorf("the boot sweep did not revert session %s", s.ID)
		}
		return
	}
	// An orderly shutdown stops the session, which reverts by itself
	// (KillMode=mixed lets its revert finish), leaving nothing for the boot.
	if !regexp.MustCompile(`session ` + s.ID + ` reverted [1-9][0-9]* change\(s\)`).MatchString(before) {
		t.Errorf("session %s did not revert itself at shutdown", s.ID)
	}
	if !strings.Contains(boot, "sweep --boot: reverted 0 changes") {
		t.Error("the boot sweep found leftovers after an orderly shutdown")
	}
}

// --- the VM ----------------------------------------------------------------------

const (
	guardPath   = "/usr/local/sbin/lawbridge-guard"
	aptFile     = "/etc/apt/apt.conf.d/99lawbridge"
	profileFile = "/etc/profile.d/zz-lawbridge.sh"
	// privateName is allowed by the lab policy but resolves to a private
	// address (labResolver), so the proxy must still refuse it.
	privateName = "private.lawbridge-lab.test"
)

type labVM struct {
	cfg    sshx.Config
	pw     string
	policy *policy.Policy
	admin  *sshx.Client // checks run on this connection, sessions on their own
}

func newLabVM(t *testing.T) *labVM {
	addr := os.Getenv("LAWBRIDGE_LAB")
	if addr == "" {
		t.Skip("LAWBRIDGE_LAB is not set")
	}
	pw := os.Getenv("LAWBRIDGE_LAB_SUDO_PASSWORD")
	if pw == "" {
		t.Fatal("LAWBRIDGE_LAB_SUDO_PASSWORD is not set")
	}
	target, err := sshx.ParseTarget(addr)
	if err != nil {
		t.Fatal(err)
	}
	testenv := filepath.Join("..", "..", "testenv")
	c := config.Default()
	c.Profiles["lab"] = config.Profile{Domains: []string{privateName}, HTTP: true}
	pol, err := c.Policy([]string{"base", "ubuntu", "lab"})
	if err != nil {
		t.Fatal(err)
	}
	l := &labVM{
		cfg: sshx.Config{
			Target:        target,
			Auth:          sshx.AuthOptions{KeyFiles: []string{envOr("LAWBRIDGE_LAB_KEY", filepath.Join(testenv, "id_ed25519"))}},
			HostKeys:      sshx.NewHostKeys(envOr("LAWBRIDGE_LAB_KNOWN_HOSTS", filepath.Join(testenv, "known_hosts"))),
			ClientVersion: "SSH-2.0-LawBridge_labtest",
		},
		pw:     pw,
		policy: pol,
	}
	l.admin = l.dial(t, nil)
	t.Cleanup(func() { l.admin.Close() })
	return l
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// dial opens a connection of its own; wrap, when set, wraps the TCP
// connection under it.
func (l *labVM) dial(t *testing.T, wrap func(net.Conn) net.Conn) *sshx.Client {
	t.Helper()
	cfg := l.cfg
	if wrap != nil {
		cfg.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			var d net.Dialer
			nc, err := d.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return wrap(nc), nil
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := sshx.Dial(ctx, cfg)
	if err != nil {
		t.Fatalf("connect to %s: %v", cfg.Target, err)
	}
	// Cleanups run last-in first-out: a session started on c is stopped
	// before c closes, as the app does.
	t.Cleanup(func() { c.Close() })
	return c
}

func (l *labVM) password() PasswordFunc {
	return func(retry bool) (string, bool) {
		if retry { // the password is right: a second prompt is a bug
			return "", false
		}
		return l.pw, true
	}
}

func (l *labVM) options(lg *labLog) Options {
	return Options{
		Host:     "lab",
		Policy:   l.policy,
		TTL:      10 * time.Minute,
		Apply:    []string{"shell", "apt"},
		Resolver: labResolver{},
		Audit:    audit.SinkFunc(func(e audit.Event) { lg.add(fmt.Sprintf("audit %+v", e)) }),
		OnMessage: func(m Message) {
			lg.add(fmt.Sprintf("guard %s %s %s", m.Kind, m.Module, m.Text))
		},
	}
}

func (l *labVM) start(t *testing.T, c *sshx.Client, change func(*Options)) (*Session, *labLog) {
	t.Helper()
	lg := &labLog{}
	o := l.options(lg)
	if change != nil {
		change(&o)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t0 := time.Now()
	s, err := Start(ctx, c, o)
	if err != nil {
		t.Fatalf("start: %v\n%s", err, lg.text())
	}
	t.Cleanup(func() {
		s.Stop()
		t.Logf("session log:\n%s", lg.text())
	})
	t.Logf("session %s on port %d ready in %v: %+v", s.ID, s.Port, time.Since(t0).Round(time.Millisecond), s.Ready)
	return s, lg
}

func labWaitDone(t *testing.T, s *Session, within time.Duration) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(within):
		t.Fatalf("the session did not end within %v", within)
	}
}

// waitClean waits until the guard reports no session and nothing left over.
func (l *labVM) waitClean(t *testing.T, within time.Duration) time.Duration {
	t.Helper()
	t0 := time.Now()
	for {
		st, err := GuardStatus(context.Background(), l.admin)
		if err == nil && st.Clean && st.Session == "" {
			return time.Since(t0).Round(100 * time.Millisecond)
		}
		if time.Since(t0) > within {
			t.Fatalf("not clean after %v: %+v %v", within, st, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// noInternet checks that the server is as it was without LawBridge: no
// proxy for apt or new shells, and nothing reachable.
func (l *labVM) noInternet(t *testing.T, when string) {
	t.Helper()
	out := l.sh(t, "apt-config dump | grep -i proxy; bash -lc 'env' | grep -i _proxy; "+
		"curl -sS -m 8 -o /dev/null http://archive.ubuntu.com/ubuntu/ 2>&1; echo rc=$?")
	if strings.Contains(strings.ToLower(out), "proxy") || strings.Contains(out, "rc=0") {
		t.Errorf("%s: the server still has a proxy or internet:\n%s", when, out)
	}
}

func (l *labVM) portClosed(t *testing.T, port int) {
	t.Helper()
	t0 := time.Now()
	for strings.Contains(l.sh(t, "ss -Hltn 'sport = :"+strconv.Itoa(port)+"'"), "LISTEN") {
		if time.Since(t0) > 30*time.Second {
			t.Errorf("port %d still listens", port)
			return
		}
		time.Sleep(time.Second)
	}
}

func (l *labVM) uid(t *testing.T) string { return strings.TrimSpace(l.sh(t, "id -u")) }

// curl runs curl as the lab user in a login shell (so with the session's
// proxy settings) and returns "<connect code> <http code> rc=<exit code>".
func (l *labVM) curl(t *testing.T, args string) string {
	t.Helper()
	return strings.TrimSpace(l.sh(t, `bash -lc 'curl -sS -m 20 -o /dev/null -w "%{http_connect} %{http_code}" `+
		args+` 2>/dev/null; echo " rc=$?"'`))
}

// labSnapshot lists what a session may touch (spec 14.1): owners, modes and
// hashes, the session's runtime files and units, and the firewall rules.
const labSnapshot = `
for p in /etc/apt /etc/profile.d /etc/environment /etc/systemd/system /etc/sudoers /etc/sudoers.d \
	/usr/local/sbin /var/lib/lawbridge /etc/containers /etc/dnf /etc/yum.conf /etc/yum.repos.d /etc/docker; do
	[ -e "$p" ] || continue
	find "$p" -xdev -printf '%y %m %u:%g %p\n'
	find "$p" -xdev -type f -exec sha256sum {} +
done | grep -v ' /var/lib/lawbridge/backup/' | sort
echo '--- session files'
find /run/lawbridge -maxdepth 1 \( -name 'env.*' -o -name session -o -name 'handshake.*' \) 2>/dev/null | sort
find /run/systemd/system /run/systemd/transient -name '*lawbridge*' 2>/dev/null | sort
echo '--- nft'
nft -s list ruleset 2>&1
echo '--- iptables'
iptables -S 2>&1
ip6tables -S 2>&1
`

func (l *labVM) snapshot(t *testing.T) string {
	t.Helper()
	return l.root(t, labSnapshot)
}

func (l *labVM) sameAs(t *testing.T, want, when string) {
	t.Helper()
	if got := l.snapshot(t); got != want {
		t.Errorf("%s, the server differs from before:\n%s", when, lineDiff(want, got))
	}
}

// sh runs cmd as the lab user; a failure fails the test.
func (l *labVM) sh(t *testing.T, cmd string) string {
	t.Helper()
	out, err := l.try(l.admin, cmd, "")
	if err != nil {
		t.Fatalf("%s: %v\n%s", cmd, err, out)
	}
	return out
}

// root runs script as root, giving sudo the password on stdin.
func (l *labVM) root(t *testing.T, script string) string {
	t.Helper()
	out, err := l.try(l.admin, "sudo -S -p '' sh -c "+shellQuote(script), l.pw+"\n")
	if err != nil {
		t.Fatalf("as root: %s: %v\n%s", firstLine(script), err, out)
	}
	return out
}

// try runs cmd on c and returns its stdout and stderr together.
func (l *labVM) try(c *sshx.Client, cmd, stdin string) (string, error) {
	s, err := c.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	out := &capBuffer{max: 64 << 20}
	s.Stdout, s.Stderr = out, out
	s.Stdin = strings.NewReader(stdin)
	done := make(chan error, 1)
	go func() { done <- s.Run(cmd) }()
	select {
	case err = <-done:
	case <-time.After(5 * time.Minute):
		s.Close()
		<-done
		err = errors.New("timed out")
	}
	return out.String(), err
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// lineDiff lists the lines only in a (-) and only in b (+).
func lineDiff(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	var out []string
	for _, x := range al {
		if !slices.Contains(bl, x) {
			out = append(out, "- "+x)
		}
	}
	for _, x := range bl {
		if !slices.Contains(al, x) {
			out = append(out, "+ "+x)
		}
	}
	return strings.Join(out, "\n")
}

type labResolver struct{}

func (labResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if host == privateName {
		return []netip.Addr{netip.MustParseAddr("10.20.30.40")}, nil
	}
	return net.DefaultResolver.LookupNetIP(ctx, network, host)
}

type labLog struct {
	mu    sync.Mutex
	lines []string
}

func (g *labLog) add(s string) {
	g.mu.Lock()
	g.lines = append(g.lines, s)
	g.mu.Unlock()
}

func (g *labLog) text() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.lines, "\n")
}

// gate stops all traffic on a connection while paused, like a network that
// drops everything.
type gate struct {
	mu sync.Mutex
	ch chan struct{} // closed while traffic flows
}

func newGate() *gate {
	ch := make(chan struct{})
	close(ch)
	return &gate{ch: ch}
}

func (g *gate) wait() {
	g.mu.Lock()
	ch := g.ch
	g.mu.Unlock()
	<-ch
}

func (g *gate) pause() {
	g.mu.Lock()
	g.ch = make(chan struct{})
	g.mu.Unlock()
}

func (g *gate) resume() {
	g.mu.Lock()
	close(g.ch)
	g.mu.Unlock()
}

type gatedConn struct {
	net.Conn
	g *gate
}

func (c *gatedConn) Read(p []byte) (int, error) {
	c.g.wait()
	n, err := c.Conn.Read(p)
	c.g.wait() // hold what arrived during a pause until it ends
	return n, err
}

func (c *gatedConn) Write(p []byte) (int, error) {
	c.g.wait()
	return c.Conn.Write(p)
}
