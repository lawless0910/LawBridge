package firewall

import (
	"fmt"
	"regexp"
	"strings"
)

// Rollback: before a change runs, the server snapshots its firewall into
// a root-only directory /run/fw-rollback.XXXXXX and starts a watchdog
// detached from the SSH session (a transient systemd unit, else setsid).
// Unless the app confirms within the deadline by creating "keep" in the
// directory, the watchdog restores the snapshot by itself, so a change
// that cuts the app off undoes itself. /run is a tmpfs: a reboot clears
// the snapshot, and as raw rulesets are only saved for boot once kept, a
// reboot also brings back the old rules.
//
// The names on the server are generic: nothing in them says which app
// made them.

// RollbackDirRE matches a rollback directory.
var RollbackDirRE = regexp.MustCompile(`^/run/fw-rollback\.[A-Za-z0-9]{6,}$`)

// engine is the tool changes go through.
func (s *State) engine() string {
	if s.Backend != BackendNone {
		return s.Backend
	}
	if s.HasTool("nft") {
		return BackendNft
	}
	return BackendIptables
}

const rbHead = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
`

// ArmScript snapshots the firewall and starts the watchdog, which
// restores it after the given seconds unless kept. It prints
// "@@armed <dir>". Run it as root.
func (s *State) ArmScript(seconds int) string {
	var b strings.Builder
	b.WriteString(rbHead)
	b.WriteString(`umask 077
rm -f /run/fw-rollback.last /run/fw-rollback.log
d=$(mktemp -d /run/fw-rollback.XXXXXX) || { echo "@@failed mktemp"; exit 1; }
fail() { echo "@@failed $1"; rm -rf "$d"; exit 1; }
{ echo 'd=$1'; echo 'export LC_ALL=C'; echo 'PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin'; } > "$d/restore.sh"
`)
	start := func(svc string) string {
		if s.init == "openrc" {
			return "rc-service " + svc + " start"
		}
		return "systemctl start " + svc
	}
	stop := func(svc string) string {
		if s.init == "openrc" {
			return "rc-service " + svc + " stop"
		}
		return "systemctl stop " + svc
	}
	switch s.engine() {
	case BackendUFW:
		b.WriteString(`tar -C / -cf "$d/conf.tar" etc/ufw etc/default/ufw || fail "snapshot /etc/ufw"
ufw status 2>/dev/null | grep -q "^Status: active" && touch "$d/active"
cat >> "$d/restore.sh" <<'FWRB'
mv /etc/ufw "$d/now.d" && tar -C / -xf "$d/conf.tar" || { rm -rf /etc/ufw; mv "$d/now.d" /etc/ufw; }
if [ -f "$d/active" ]; then
  if ufw status | grep -q "^Status: active"; then ufw reload; else ufw --force enable; fi
elif ufw status | grep -q "^Status: active"; then
  ufw disable
fi
echo "ufw restored"
FWRB
`)
	case BackendFirewalld:
		enabled := `systemctl is-enabled firewalld 2>/dev/null | grep -q "^enabled"`
		enable, disable := "systemctl enable firewalld", "systemctl disable firewalld"
		if s.init == "openrc" {
			enabled = `rc-update show default 2>/dev/null | grep -q " firewalld "`
			enable, disable = "rc-update add firewalld default", "rc-update del firewalld default"
		}
		fmt.Fprintf(&b, `tar -C / -cf "$d/conf.tar" etc/firewalld || fail "snapshot /etc/firewalld"
firewall-cmd --state >/dev/null 2>&1 && touch "$d/running"
%s && touch "$d/enabled"
cat >> "$d/restore.sh" <<'FWRB'
mv /etc/firewalld "$d/now.d" && tar -C / -xf "$d/conf.tar" || { rm -rf /etc/firewalld; mv "$d/now.d" /etc/firewalld; }
if [ -f "$d/enabled" ]; then %s; else %s; fi
if [ -f "$d/running" ]; then
  if firewall-cmd --state >/dev/null 2>&1; then firewall-cmd --reload; else %s; fi
%selse
  firewall-cmd --state >/dev/null 2>&1 && %s
fi
echo "firewalld restored"
FWRB
`, enabled, enable, disable, start("firewalld"), s.fwdRuntimeOnly(), stop("firewalld"))
	case BackendNft:
		tables := append([]string{}, s.nftTables...)
		if !strings.Contains(strings.Join(tables, "\n"), "inet "+OwnTable) {
			tables = append(tables, "inet "+OwnTable)
		}
		for i, t := range tables {
			if f := strings.Fields(t); len(f) != 2 || !nameRE.MatchString(f[0]) || !nameRE.MatchString(f[1]) {
				continue
			}
			fmt.Fprintf(&b, `nft list table %[2]s > "$d/nft.%[1]d" 2>/dev/null || rm -f "$d/nft.%[1]d"
cat >> "$d/restore.sh" <<'FWRB'
{ echo "add table %[2]s"; echo "delete table %[2]s"; if [ -f "$d/nft.%[1]d" ]; then cat "$d/nft.%[1]d"; fi; } > "$d/load.%[1]d" && nft -f "$d/load.%[1]d" && echo "table %[2]s restored"
FWRB
`, i, t)
		}
	case BackendIptables:
		// No filter table yet (nothing loaded it): restoring an empty one
		// undoes rules added to it.
		b.WriteString(`iptables-save > "$d/v4" || fail "iptables-save"
grep -q "^\*filter" "$d/v4" || printf "*filter\n:INPUT ACCEPT [0:0]\n:FORWARD ACCEPT [0:0]\n:OUTPUT ACCEPT [0:0]\nCOMMIT\n" >> "$d/v4"
cat >> "$d/restore.sh" <<'FWRB'
iptables-restore < "$d/v4" && echo "iptables restored"
FWRB
`)
		if s.ipt6 {
			b.WriteString(`ip6tables-save > "$d/v6" || fail "ip6tables-save"
grep -q "^\*filter" "$d/v6" || printf "*filter\n:INPUT ACCEPT [0:0]\n:FORWARD ACCEPT [0:0]\n:OUTPUT ACCEPT [0:0]\nCOMMIT\n" >> "$d/v6"
cat >> "$d/restore.sh" <<'FWRB'
ip6tables-restore < "$d/v6" && echo "ip6tables restored"
FWRB
`)
		}
	}
	fmt.Fprintf(&b, `cat > "$d/watch.sh" <<'FWRB'
d=$1
i=0
while [ $i -lt %d ] && [ ! -f "$d/keep" ] && [ ! -f "$d/now" ]; do sleep 1; i=$((i+1)); done
if [ -f "$d/keep" ]; then rm -rf "$d"; exit 0; fi
touch "$d/restoring"
sh "$d/restore.sh" "$d" > /run/fw-rollback.log 2>&1
[ -f "$d/now" ] || date '+%%Y-%%m-%%d %%H:%%M:%%S' > /run/fw-rollback.last
rm -rf "$d"
FWRB
started=
if [ -d /run/systemd/system ] && command -v systemd-run >/dev/null 2>&1; then
  systemd-run --quiet --unit="fw-rollback-${d##*.}" /bin/sh "$d/watch.sh" "$d" </dev/null >/dev/null 2>&1 && started=1
fi
if [ -z "$started" ]; then
  if command -v setsid >/dev/null 2>&1; then
    setsid /bin/sh "$d/watch.sh" "$d" </dev/null >/dev/null 2>&1 &
  else
    nohup sh "$d/watch.sh" "$d" </dev/null >/dev/null 2>&1 &
  fi
fi
echo "@@armed $d"
`, seconds)
	return b.String()
}

// fwdRuntimeOnly adds back, after a reload, what was only in firewalld's
// running config: a reload loses it.
func (s *State) fwdRuntimeOnly() string {
	var b strings.Builder
	for _, r := range s.Rules {
		if r.Runtime != "runtime" {
			continue
		}
		parts := strings.SplitN(r.ID, "|", 4)
		if len(parts) != 4 || !zoneRE.MatchString(parts[1]) || strings.ContainsAny(parts[3], "\n\x00") {
			continue
		}
		flag := map[string]string{"service": "--add-service=", "port": "--add-port=", "rich": "--add-rich-rule=", "source": "--add-source="}[parts[2]]
		if flag != "" {
			fmt.Fprintf(&b, "  firewall-cmd --zone=%s %s%s\n", parts[1], flag, q(parts[3]))
		}
	}
	return b.String()
}

// KeepScript confirms a change: the watchdog stops and the snapshot goes,
// then the change is saved for boot. It prints @@kept, or @@reverted when
// the watchdog had already restored the firewall.
func KeepScript(dir string, p Plan) (string, error) {
	if !RollbackDirRE.MatchString(dir) {
		return "", fmt.Errorf("thư mục hoàn tác %q không hợp lệ", dir)
	}
	return rbHead + "d=" + dir + `
if [ -d "$d" ]; then
  touch "$d/keep"
  i=0
  while [ -d "$d" ]; do
    sleep 1; i=$((i+1))
    # A watchdog that is gone left nothing to stop.
    if [ $i -ge 3 ] && [ ! -f "$d/restoring" ]; then rm -rf "$d"; break; fi
    [ $i -ge 90 ] && break
  done
fi
if [ -f /run/fw-rollback.last ]; then echo "@@reverted $(cat /run/fw-rollback.last)"; cat /run/fw-rollback.log 2>/dev/null; exit 0; fi
echo @@kept
` + strings.TrimPrefix(p.SaveScript(), rbHead), nil
}

// RevertScript undoes a change now, without waiting for the deadline. It
// prints @@reverted and what the restore said.
func RevertScript(dir string) (string, error) {
	if !RollbackDirRE.MatchString(dir) {
		return "", fmt.Errorf("thư mục hoàn tác %q không hợp lệ", dir)
	}
	return rbHead + "d=" + dir + `
if [ ! -d "$d" ]; then
  echo "@@gone"; cat /run/fw-rollback.log 2>/dev/null; exit 0
fi
touch "$d/now"
i=0
while [ -d "$d" ]; do
  sleep 1; i=$((i+1))
  if [ $i -ge 3 ] && [ ! -f "$d/restoring" ]; then
    # No watchdog: restore here.
    touch "$d/restoring"
    sh "$d/restore.sh" "$d" > /run/fw-rollback.log 2>&1
    rm -rf "$d"
  fi
  [ $i -ge 90 ] && break
done
echo "@@reverted"
cat /run/fw-rollback.log 2>/dev/null
`, nil
}
