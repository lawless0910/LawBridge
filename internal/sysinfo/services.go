package sysinfo

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The services tool: a server's services, their state and their log, on
// whatever init the server runs. svcLib, a small sh library sent with
// every script, finds the init and does the work:
//
//   - systemd: systemctl and the journal;
//   - OpenRC (Alpine, Gentoo, Artix): rc-service, rc-update;
//   - runit (Void, Artix): sv, the service directory's links;
//   - SysV init (Devuan, CentOS 6, Debian without systemd): the
//     /etc/init.d scripts, service, update-rc.d or chkconfig;
//   - Slackware's /etc/rc.d/rc.* scripts (enabled when executable).
//
// Without a journal, the log is the service's own file under /var/log,
// or the syslog file's lines that name it.
//
// Every name put into a script is checked against unitRE first and
// single-quoted; the library also checks that the service exists.

// Inits, as ServiceList.Init reports them.
const (
	InitSystemd = "systemd"
	InitOpenRC  = "openrc"
	InitRunit   = "runit"
	InitSysV    = "sysv"
	InitRCD     = "rcd"
	InitNone    = "none"
)

const svcLib = `export LC_ALL=C SYSTEMD_COLORS=0 SYSTEMD_PAGER=
T=; timeout 5 true 2>/dev/null && T="timeout 10"
A=; R=; D=; L=; OE=
if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then I=systemd
elif command -v rc-service >/dev/null 2>&1 && [ -d /etc/init.d ]; then I=openrc; D=/etc/init.d
else
  for d in /var/service /run/runit/service /etc/service /service; do [ -d "$d" ] && { R=$d; break; }; done
  if [ -n "$R" ] && command -v sv >/dev/null 2>&1; then I=runit; A=/etc/sv; [ -d /etc/runit/sv ] && A=/etc/runit/sv
  elif [ -f /etc/slackware-version ]; then I=rcd
  elif [ -d /etc/init.d ] || [ -d /etc/rc.d/init.d ]; then I=sysv; D=/etc/init.d; [ -d "$D" ] || D=/etc/rc.d/init.d
  else I=none; fi
fi
if [ $I = sysv ]; then
  L=$(runlevel 2>/dev/null | awk '{print $2}')
  case $L in [1-5]) ;; *) L=$(sed -n 's/^id:\([0-9]\):initdefault:.*/\1/p' /etc/inittab 2>/dev/null); L=${L:-2};; esac
fi
skip() { case $1 in README|skeleton|rc|rcS|rc.local|functions|halt|killall|single|reboot|sendsigs|umountfs|umountroot|*.dpkg-*|*.rpm*|*.sh|*~|*.orig|*.new|*.conf|*.bak) return 0;; esac; return 1; }
names() { case $I in
  openrc|sysv) for f in "$D"/*; do n=${f##*/}; [ -f "$f" ] && [ -x "$f" ] || continue; skip "$n" || echo "$n"; done;;
  runit) for f in "$A"/* "$R"/*; do [ -d "$f" ] && echo "${f##*/}"; done | sort -u;;
  rcd) for f in /etc/rc.d/rc.*; do n=${f#/etc/rc.d/rc.}; [ -f "$f" ] || continue
    case $n in 0|4|6|K|M|S|local|local_shutdown|inet1|inet2|modules*|sysvinit|loop|*.conf|*.new|*.orig|*~) continue;; esac; echo "$n"; done;;
  esac; }
known() { names | grep -qxF -- "$1"; }
sfile() { case $I in
  openrc|sysv) echo "$D/$1";;
  runit) if [ -d "$A/$1" ]; then echo "$A/$1"; else echo "$R/$1"; fi;;
  rcd) echo "/etc/rc.d/rc.$1";;
  esac; }
st() { case $I in
  openrc) x=$(rc-service "$1" status 2>&1 | sed -n 's/.*status: *\([a-z]*\).*/\1/p' | head -n1); echo "${x:-unknown}";;
  runit) if [ -e "$R/$1" ]; then x=$(sv status "$R/$1" 2>/dev/null | cut -d: -f1); echo "${x:-unknown}"; else echo down; fi;;
  sysv) if grep -q status "$D/$1" 2>/dev/null; then $T "$D/$1" status >/dev/null 2>&1; echo "lsb$?"; else echo unknown; fi;;
  rcd) x=$(head -n1 "/var/run/$1.pid" 2>/dev/null)
    if { [ -n "$x" ] && [ -d "/proc/$x" ]; } || pidof "$1" >/dev/null 2>&1; then echo running; else echo unknown; fi;;
  esac; }
ena() { case $I in
  openrc) echo "$OE" | grep -qxF -- "$1" && echo enabled || echo disabled;;
  runit) [ -e "$R/$1" ] && echo enabled || echo disabled;;
  sysv) for x in /etc/rc$L.d/S*"$1" /etc/rc.d/rc$L.d/S*"$1"; do
      case ${x##*/} in S[0-9][0-9]"$1"|S"$1") [ -e "$x" ] && { echo enabled; return; };; esac
    done; echo disabled;;
  rcd) [ -x "/etc/rc.d/rc.$1" ] && echo enabled || echo disabled;;
  esac; }
desc() { f=$(sfile "$1"); [ -f "$f" ] || return 0
  sed -n -e 's/^description=["'"'"']\(.*\)["'"'"'] *$/\1/p' -e 's/^# *Short-Description: *//p' -e 's/^# *description: *//p' "$f" 2>/dev/null | head -n1; }
oe() { [ $I = openrc ] && OE=$(rc-update show -v 2>/dev/null | awk -F'|' '{gsub(/[ \t]/, "", $1); gsub(/^[ \t]+|[ \t]+$/, "", $2); if ($2 != "") print $1}'); return 0; }
line() { printf '%s\t%s\t%s\t%s\n' "$1" "$(st "$1")" "$(ena "$1")" "$(desc "$1")"; }
svc_list() { echo @@init; echo $I
  case $I in
  systemd) echo @@units
    systemctl list-units --type=service --all --no-legend --no-pager --plain 2>/dev/null || systemctl list-units --type=service --all --no-legend --no-pager
    echo @@files; systemctl list-unit-files --type=service --no-legend --no-pager;;
  none) ;;
  *) oe; echo @@svc; names | while read -r n; do line "$n"; done;;
  esac; echo @@end; }
svc_detail() { echo @@init; echo $I
  case $I in
  systemd) echo @@show
    systemctl show "$1" -p Id,Description,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,MainPID,ActiveEnterTimestamp,ExecMainStartTimestamp,MemoryCurrent,TasksCurrent,NRestarts,Result
    echo @@end; systemctl cat --no-pager "$1" 2>&1;;
  none) echo @@end;;
  *) known "$1" || { echo @@missing; echo @@end; return 0; }
    oe; echo @@svc; line "$1"; echo @@path; sfile "$1"; echo @@status
    case $I in
    openrc) rc-service "$1" status 2>&1;;
    runit) if [ -e "$R/$1" ]; then sv status "$R/$1" 2>&1; else echo "not enabled: no link in $R"; fi;;
    sysv) if grep -q status "$D/$1"; then $T "$D/$1" status 2>&1 | head -n 30; else echo "the script has no status command"; fi;;
    rcd) if grep -q status "/etc/rc.d/rc.$1"; then $T sh "/etc/rc.d/rc.$1" status 2>&1 | head -n 30; fi;;
    esac
    echo @@end; f=$(sfile "$1")
    if [ $I = runit ]; then
      for x in run finish check conf log/run; do [ -f "$f/$x" ] && { echo "# $f/$x"; cat "$f/$x"; echo; }; done
    else
      echo "# $f"; cat "$f"
      for x in "/etc/conf.d/$1" "/etc/default/$1" "/etc/sysconfig/$1"; do [ -f "$x" ] && { echo; echo "# $x"; cat "$x"; }; done
    fi;;
  esac; return 0; }
quiet() { o=$(mktemp) || return 1; "$@" >"$o" 2>&1 </dev/null; r=$?; cat "$o"; rm -f "$o"; return $r; }
svc_act() { a=$1; n=$2
  case $I in
  systemd) systemctl "$a" --no-ask-password "$n"; return;;
  none) echo "no supported init system"; return 1;;
  esac
  known "$n" || { echo "no such service: $n"; return 1; }
  case $I.$a in
  openrc.enable) rc-update add "$n" default;;
  openrc.disable) for r in $(rc-update show -v 2>/dev/null | awk -F'|' -v n="$n" '{s = $1; gsub(/[ \t]/, "", s)} s == n {print $2}'); do rc-update del "$n" "$r" || return 1; done;;
  openrc.*) quiet rc-service "$n" "$a";;
  runit.enable) [ -e "$R/$n" ] || ln -s "$A/$n" "$R/$n";;
  runit.disable) if [ -L "$R/$n" ]; then rm "$R/$n"; elif [ -e "$R/$n" ]; then echo "$R/$n is not a link: remove it by hand"; return 1; fi;;
  runit.*) [ -e "$R/$n" ] || { echo "not enabled: enable it first"; return 1; }; quiet sv "$a" "$R/$n";;
  sysv.enable) if command -v update-rc.d >/dev/null 2>&1; then update-rc.d "$n" defaults >/dev/null 2>&1; update-rc.d "$n" enable
    elif command -v chkconfig >/dev/null 2>&1; then chkconfig --add "$n" 2>/dev/null; chkconfig "$n" on
    else echo "neither update-rc.d nor chkconfig is installed"; return 1; fi;;
  sysv.disable) if command -v update-rc.d >/dev/null 2>&1; then update-rc.d "$n" disable
    elif command -v chkconfig >/dev/null 2>&1; then chkconfig "$n" off
    else echo "neither update-rc.d nor chkconfig is installed"; return 1; fi;;
  sysv.*) if command -v service >/dev/null 2>&1; then quiet service "$n" "$a"; else quiet "$D/$n" "$a"; fi;;
  rcd.enable) chmod +x "/etc/rc.d/rc.$n";;
  rcd.disable) chmod -x "/etc/rc.d/rc.$n";;
  rcd.*) quiet sh "/etc/rc.d/rc.$n" "$a";;
  esac; }
svc_textlog() { n=$1; N=$2; P=$3; C=$4
  known "$n" || { echo "-- source: none"; return 0; }
  F=; G=
  for x in "/var/log/$n/current" "/var/log/$n.log" "/var/log/$n/error.log" "/var/log/$n/$n.log"; do [ -s "$x" ] && { F=$x; break; }; done
  if [ -z "$F" ]; then G=1
    for x in /var/log/messages /var/log/syslog /var/log/socklog/everything/current /var/log/everything/current; do [ -f "$x" ] && { F=$x; break; }; done
  fi
  [ -n "$F" ] || { echo "-- source: none"; return 0; }
  M="(^|[^A-Za-z0-9_.-])$(printf '%s' "$n" | sed 's/[.+]/\\&/g')d?(\[[0-9]+\])?:"
  case $P in warning) Q='warn|err|fail|crit|fatal|emerg|alert|panic';; err) Q='err|fail|crit|fatal|emerg|alert|panic';; *) Q=;; esac
  z=$(wc -c < "$F" | tr -d ' ')
  if [ -n "$C" ] && [ "$C" -le "$z" ]; then tail -c +$((C + 1)) "$F"; else tail -n 200000 "$F"; fi |
    if [ -n "$G" ]; then grep -i -E "$M"; else cat; fi |
    if [ -n "$Q" ]; then grep -i -E "$Q"; else cat; fi |
    tail -n "$N"
  echo "-- cursor: o$z"
  echo "-- source: $F${G:+ (lines naming $n)}"
}
`

// Service is one service.
type Service struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Load        string `json:"load"`    // loaded, not-found, masked…
	Active      string `json:"active"`  // active, inactive, failed, unknown…
	Sub         string `json:"sub"`     // running, exited, dead…
	Enabled     string `json:"enabled"` // enabled, disabled, static…; "" unknown
}

// ServiceList is what the services tool opens on.
type ServiceList struct {
	Init     string    `json:"init"`
	Services []Service `json:"services"`
	Journal  bool      `json:"journal"` // logs come from the journal: the time filter works
}

var unitRE = regexp.MustCompile(`^[A-Za-z0-9@:_.+\\-]+$`)

func quote(s string) string { return "'" + s + "'" }

// CheckUnit says whether name is a service name a script can carry.
func CheckUnit(name string) error {
	if len(name) > 200 || !unitRE.MatchString(name) || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") ||
		strings.HasSuffix(name, "@.service") {
		return fmt.Errorf("tên service không hợp lệ: %q", name)
	}
	return nil
}

// ServicesScript lists the services.
const ServicesScript = svcLib + "svc_list\n"

// ParseServices reads what ServicesScript printed, sorted by name.
func ParseServices(out string) (ServiceList, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return ServiceList{}, fmt.Errorf("không đọc được danh sách service (%s)", lastLine(out))
	}
	l := ServiceList{Init: first(sec["init"])}
	switch l.Init {
	case InitSystemd:
		l.Journal = true
		l.Services = systemdServices(sec)
	case InitNone, "":
		return ServiceList{}, fmt.Errorf("không nhận ra hệ thống init của server (systemd, OpenRC, runit, SysV, Slackware)")
	default:
		for _, line := range sec["svc"] {
			if s, ok := nativeService(l.Init, line); ok {
				l.Services = append(l.Services, s)
			}
		}
	}
	if l.Services == nil {
		l.Services = []Service{}
	}
	slices.SortFunc(l.Services, func(a, b Service) int { return strings.Compare(a.Name, b.Name) })
	return l, nil
}

func systemdServices(sec map[string][]string) []Service {
	files := map[string]string{}
	for _, l := range sec["files"] {
		if f := strings.Fields(l); len(f) >= 2 && strings.HasSuffix(f[0], ".service") {
			files[f[0]] = f[1]
		}
	}
	seen := map[string]bool{}
	var list []Service
	for _, l := range sec["units"] {
		f := strings.Fields(strings.TrimLeft(strings.TrimSpace(l), "●*× "))
		if len(f) < 4 || !strings.HasSuffix(f[0], ".service") || seen[f[0]] {
			continue
		}
		s := Service{Name: f[0], Load: f[1], Active: f[2], Sub: f[3], Description: strings.Join(f[4:], " ")}
		s.Enabled = files[s.Name]
		if s.Enabled == "" {
			if i := strings.IndexByte(s.Name, '@'); i > 0 { // an instance: its template's state
				s.Enabled = files[s.Name[:i]+"@.service"]
			}
		}
		if s.Load == "not-found" && s.Active == "inactive" {
			continue // a name something refers to, nothing installed
		}
		seen[s.Name] = true
		list = append(list, s)
	}
	for name, state := range files {
		if seen[name] || strings.HasSuffix(name, "@.service") {
			continue
		}
		s := Service{Name: name, Load: "loaded", Active: "inactive", Sub: "dead", Enabled: state}
		if state == "masked" {
			s.Load = "masked"
		}
		list = append(list, s)
	}
	return list
}

// nativeState maps what the library says of a service on init to
// systemd's words, which the GUI shows.
func nativeState(init, st string) (active, sub string) {
	switch init + "." + st {
	case "openrc.started", "runit.run", "sysv.lsb0", "rcd.running":
		return "active", "running"
	case "openrc.stopped", "runit.down", "sysv.lsb3":
		return "inactive", "dead"
	case "openrc.crashed":
		return "failed", "crashed"
	case "runit.fail", "sysv.lsb1", "sysv.lsb2":
		return "failed", "dead"
	case "openrc.starting":
		return "activating", "start"
	case "openrc.stopping", "runit.finish":
		return "deactivating", "stop"
	case "openrc.inactive":
		return "inactive", "inactive"
	}
	return "unknown", ""
}

// nativeService reads a "name state enabled description" line.
func nativeService(init, line string) (Service, bool) {
	f := strings.SplitN(strings.TrimRight(line, "\r"), "\t", 4)
	if len(f) < 3 || CheckUnit(f[0]) != nil {
		return Service{}, false
	}
	s := Service{Name: f[0], Load: "loaded", Enabled: f[2]}
	s.Active, s.Sub = nativeState(init, f[1])
	if len(f) == 4 {
		s.Description = strings.TrimSpace(f[3])
	}
	return s, true
}

// DetailScript shows one service: its state and its definition.
func DetailScript(unit string) (string, error) {
	if err := CheckUnit(unit); err != nil {
		return "", err
	}
	return svcLib + "svc_detail " + quote(unit) + "\n", nil
}

// Detail is a service in full.
type Detail struct {
	Service
	Init     string `json:"init"`
	Path     string `json:"path"`
	PID      int    `json:"pid"`
	Since    string `json:"since"`  // when it became active
	Memory   int64  `json:"memory"` // bytes; -1 unknown
	Tasks    int    `json:"tasks"`  // -1 unknown
	Restarts int    `json:"restarts"`
	Result   string `json:"result"` // success, exit-code, timeout…
	Status   string `json:"status"` // what the init says of it, without systemd
	Unit     string `json:"unit"`   // the unit file, or the init script
}

// ParseDetail reads what DetailScript printed.
func ParseDetail(out string) (Detail, error) {
	out = strings.ReplaceAll(out, "\r", "")
	head, cat, ok := strings.Cut(out, "\n@@end\n")
	if !ok {
		head, cat, ok = strings.Cut(out, "@@end\n")
	}
	if !ok {
		return Detail{}, fmt.Errorf("không đọc được service (%s)", lastLine(out))
	}
	sec := sections(head)
	init := first(sec["init"])
	if _, missing := sec["missing"]; missing {
		return Detail{}, fmt.Errorf("không thấy service này trên server")
	}
	if init != InitSystemd && init != "" {
		if init == InitNone {
			return Detail{}, fmt.Errorf("không nhận ra hệ thống init của server")
		}
		s, ok := nativeService(init, first(sec["svc"]))
		if !ok {
			return Detail{}, fmt.Errorf("không đọc được service (%s)", lastLine(head))
		}
		return Detail{Service: s, Init: init, Path: first(sec["path"]), Memory: -1, Tasks: -1,
			Status: strings.TrimSpace(strings.Join(sec["status"], "\n")), Unit: strings.TrimRight(cat, "\n")}, nil
	}
	p := map[string]string{}
	for _, l := range sec["show"] {
		if k, v, ok := strings.Cut(l, "="); ok {
			p[k] = v
		}
	}
	num := func(k string) int64 {
		n, err := strconv.ParseInt(p[k], 10, 64)
		if err != nil {
			return -1 // [not set], or a value systemd could not read
		}
		return n
	}
	d := Detail{
		Service: Service{Name: p["Id"], Description: p["Description"], Load: p["LoadState"],
			Active: p["ActiveState"], Sub: p["SubState"], Enabled: p["UnitFileState"]},
		Init: InitSystemd, Path: p["FragmentPath"], Since: p["ActiveEnterTimestamp"], Result: p["Result"],
		Memory: num("MemoryCurrent"), Tasks: int(num("TasksCurrent")),
		PID: max(0, int(num("MainPID"))), Restarts: max(0, int(num("NRestarts"))),
		Unit: strings.TrimRight(cat, "\n"),
	}
	if d.Since == "" {
		d.Since = p["ExecMainStartTimestamp"]
	}
	if d.Memory > 1<<60 { // UINT64_MAX: not counted
		d.Memory = -1
	}
	if d.Name == "" {
		return Detail{}, fmt.Errorf("không đọc được service (%s)", lastLine(head))
	}
	return d, nil
}

// LogQuery picks log lines of a service.
type LogQuery struct {
	Unit     string `json:"unit"`
	Lines    int    `json:"lines"`    // the last n; 0 means 200
	Priority string `json:"priority"` // "", "warning", "err"
	Since    string `json:"since"`    // "", "1h", "24h", "today", "boot"; the journal only
	Cursor   string `json:"cursor"`   // only lines after it (following)
}

var (
	cursorRE     = regexp.MustCompile(`^[A-Za-z0-9=;_\-]+$`)
	textCursorRE = regexp.MustCompile(`^o[0-9]{1,18}$`)
)

var logSince = map[string]string{"1h": `--since "1 hour ago"`, "24h": `--since "24 hours ago"`, "today": "--since today", "boot": "-b"}

// LogScript reads the log for q: the journal with systemd, else the
// service's log file or the syslog lines naming it.
func LogScript(q LogQuery) (string, error) {
	if err := CheckUnit(q.Unit); err != nil {
		return "", err
	}
	cmd := []string{"journalctl", "--no-pager", "-o", "short-iso", "--show-cursor", "-u", quote(q.Unit)}
	switch q.Priority {
	case "":
	case "warning", "err":
		cmd = append(cmd, "-p", q.Priority)
	default:
		return "", fmt.Errorf("mức log không hợp lệ: %q", q.Priority)
	}
	n := q.Lines
	if n <= 0 {
		n = 200
	}
	n = min(n, 20000)
	textCursor := ""
	if q.Cursor != "" {
		if !cursorRE.MatchString(q.Cursor) {
			return "", fmt.Errorf("cursor không hợp lệ")
		}
		cmd = append(cmd, "--after-cursor="+quote(q.Cursor))
		if textCursorRE.MatchString(q.Cursor) {
			textCursor = q.Cursor[1:]
		}
	} else {
		cmd = append(cmd, "-n", strconv.Itoa(n))
		if q.Since != "" {
			s, ok := logSince[q.Since]
			if !ok {
				return "", fmt.Errorf("khoảng thời gian không hợp lệ: %q", q.Since)
			}
			cmd = append(cmd, s)
		}
	}
	text := fmt.Sprintf("svc_textlog %s %d '%s' '%s'", quote(q.Unit), n, q.Priority, textCursor)
	return svcLib + "if [ $I = systemd ]; then echo '-- source: journal'; " + strings.Join(cmd, " ") + "; else " + text + "; fi\n", nil
}

// Log is log lines and where they stop.
type Log struct {
	Lines  []string `json:"lines"`
	Cursor string   `json:"cursor"` // "" when nothing was shown
	Source string   `json:"source"` // journal, a file, or none
}

// ParseLog reads what LogScript printed.
func ParseLog(out string) Log {
	var l Log
	for _, line := range strings.Split(strings.TrimRight(strings.ReplaceAll(out, "\r", ""), "\n"), "\n") {
		if c, ok := strings.CutPrefix(line, "-- cursor: "); ok {
			l.Cursor = strings.TrimSpace(c)
			continue
		}
		if s, ok := strings.CutPrefix(line, "-- source: "); ok {
			l.Source = strings.TrimSpace(s)
			continue
		}
		if line == "" || line == "-- No entries --" {
			continue
		}
		l.Lines = append(l.Lines, line)
	}
	return l
}

// Actions are what the services tool can do to a service.
var Actions = []string{"start", "stop", "restart", "reload", "enable", "disable"}

// ActionScript runs action on unit, the init's way.
func ActionScript(action, unit string) (string, error) {
	if err := CheckUnit(unit); err != nil {
		return "", err
	}
	if !slices.Contains(Actions, action) {
		return "", fmt.Errorf("thao tác không hợp lệ: %q", action)
	}
	return svcLib + "svc_act " + action + " " + quote(unit), nil
}
