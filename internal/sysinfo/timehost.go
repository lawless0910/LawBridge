package sysinfo

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The hostname and time tool: the server's names, time zone, clock and
// time synchronisation (chrony, systemd-timesyncd, ntpd, BusyBox ntpd),
// and changing them. Everything runs as root on the tool shell, with
// hostnamectl and timedatectl where systemd runs and plain files where it
// does not.

// TimeHostScript prints the state in @@sections.
const TimeHostScript = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
has() { command -v "$1" >/dev/null 2>&1; }
sd=; [ -d /run/systemd/system ] && sd=1
echo @@init
if [ -n "$sd" ]; then echo systemd; elif has rc-service; then echo openrc; else echo sysv; fi
echo @@host
hostname 2>/dev/null || cat /proc/sys/kernel/hostname
echo @@static
for f in /etc/hostname /etc/HOSTNAME; do [ -s "$f" ] && { head -n1 "$f"; break; }; done
echo @@pretty
[ -n "$sd" ] && has hostnamectl && hostnamectl --pretty 2>/dev/null
echo @@fqdn
hostname -f 2>/dev/null
echo @@hosts
grep -v '^[[:space:]]*#' /etc/hosts 2>/dev/null | grep -v '^[[:space:]]*$'
echo @@tz
z=; [ -n "$sd" ] && has timedatectl && z=$(timedatectl show -p Timezone --value 2>/dev/null)
[ -z "$z" ] && [ -n "$sd" ] && has timedatectl && z=$(timedatectl status 2>/dev/null | sed -n 's/^ *Time zone: \([^ ]*\).*/\1/p')
[ -z "$z" ] && [ -L /etc/localtime ] && z=$(readlink /etc/localtime | sed -n 's|.*zoneinfo/||p')
[ -z "$z" ] && [ -s /etc/timezone ] && z=$(head -n1 /etc/timezone)
echo "$z"
echo @@now
date +%s
date '+%Y-%m-%d %H:%M:%S %Z (%z)'
echo @@timedatectl
[ -n "$sd" ] && has timedatectl && timedatectl status 2>/dev/null
echo @@ntp
unit_ok() { if [ -n "$sd" ]; then systemctl cat "$1.service" >/dev/null 2>&1; else [ -e "/etc/init.d/$1" ]; fi; }
is_up() { if [ -n "$sd" ]; then systemctl is-active --quiet "$1" 2>/dev/null; else pidof "$2" >/dev/null 2>&1 || pgrep -x "$2" >/dev/null 2>&1; fi; }
kind=; svc=; up=no
for pass in up any; do
  for e in chrony:chronyd:chronyd chrony:chrony:chronyd timesyncd:systemd-timesyncd:systemd-timesyncd ntpd:ntpd:ntpd ntpd:ntp:ntpd ntpd:ntpsec:ntpd openntpd:openntpd:ntpd; do
    k=${e%%:*}; r=${e#*:}; u=${r%%:*}; p=${r#*:}
    unit_ok "$u" || continue
    if [ $pass = up ]; then is_up "$u" "$p" || continue; up=yes; fi
    kind=$k; svc=$u; break 2
  done
done
if [ "$kind" = ntpd ]; then b=$(command -v ntpd 2>/dev/null); [ -n "$b" ] && readlink -f "$b" | grep -q busybox && kind=busybox; fi
echo "kind=$kind svc=$svc running=$up"
if [ -n "$sd" ] && [ -n "$svc" ]; then systemctl is-enabled "$svc" 2>/dev/null | sed 's/^/enabled=/'
elif has rc-update && [ -n "$svc" ]; then rc-update show default 2>/dev/null | grep -qw "$svc" && echo enabled=enabled || echo enabled=disabled; fi
echo @@servers
case $kind in
chrony) for f in /etc/chrony.conf /etc/chrony/chrony.conf /etc/chrony/conf.d/*.conf /etc/chrony/sources.d/*.sources /etc/chrony.d/*.conf; do [ -f "$f" ] && grep -E '^[[:space:]]*(server|pool|peer)[[:space:]]' "$f" | sed "s|^|$f: |"; done;;
timesyncd) for f in /etc/systemd/timesyncd.conf /etc/systemd/timesyncd.conf.d/*.conf; do [ -f "$f" ] && grep -E '^[[:space:]]*(NTP|FallbackNTP)=' "$f" | sed "s|^|$f: |"; done;;
ntpd|openntpd) for f in /etc/ntp.conf /etc/ntpsec/ntp.conf /etc/ntpd.conf; do [ -f "$f" ] && grep -E '^[[:space:]]*(server|servers|pool|peer)[[:space:]]' "$f" | sed "s|^|$f: |"; done;;
busybox) [ -f /etc/conf.d/ntpd ] && grep -E '^NTPD_OPTS' /etc/conf.d/ntpd | sed 's|^|/etc/conf.d/ntpd: |';;
esac
echo @@sync
[ "$up" = yes ] && case $kind in
chrony) has chronyc && { chronyc -n tracking 2>/dev/null; echo; chronyc -n sources 2>/dev/null; };;
timesyncd) [ -n "$sd" ] && { timedatectl timesync-status 2>/dev/null || timedatectl show-timesync 2>/dev/null; };;
ntpd) has ntpq && ntpq -pn 2>/dev/null;;
esac
echo @@pve
[ -d /etc/pve ] && echo yes
echo @@cloud
if [ -f /etc/cloud/cloud.cfg ]; then
  if grep -hqE '^[[:space:]]*preserve_hostname:[[:space:]]*true' /etc/cloud/cloud.cfg /etc/cloud/cloud.cfg.d/*.cfg 2>/dev/null; then echo preserve; else echo cloudinit; fi
fi
echo @@zones
if [ -n "$sd" ] && has timedatectl && timedatectl list-timezones >/dev/null 2>&1; then timedatectl list-timezones
elif [ -d /usr/share/zoneinfo ]; then
  (cd /usr/share/zoneinfo && find . -type f 2>/dev/null | sed 's|^\./||' | grep -E '^(Africa|America|Antarctica|Arctic|Asia|Atlantic|Australia|Europe|Indian|Pacific|Etc)/|^UTC$' | sort)
fi
echo @@tools
for t in hostnamectl timedatectl chronyc ntpq ntpd hwclock; do has $t && echo $t; done
echo @@end
`

// TimeHost is what TimeHostScript found.
type TimeHost struct {
	Init     string   `json:"init"`
	Hostname string   `json:"hostname"` // the running one
	Static   string   `json:"static"`   // /etc/hostname
	Pretty   string   `json:"pretty,omitempty"`
	FQDN     string   `json:"fqdn,omitempty"`
	Hosts    []string `json:"hosts"` // /etc/hosts lines naming the host
	Timezone string   `json:"timezone"`
	Now      int64    `json:"now"` // unix seconds on the server
	Local    string   `json:"local"`
	RTCLocal bool     `json:"rtc_local,omitempty"` // the hardware clock keeps local time

	// Time synchronisation.
	NTPKind    string   `json:"ntp_kind"` // chrony, timesyncd, ntpd, busybox, openntpd, "" none
	NTPService string   `json:"ntp_service,omitempty"`
	NTPRunning bool     `json:"ntp_running"`
	NTPEnabled string   `json:"ntp_enabled,omitempty"` // enabled, disabled...
	Synced     string   `json:"synced"`                // yes, no, "" unknown
	Servers    []string `json:"servers"`               // configured, "file: line"
	SyncDetail string   `json:"sync_detail,omitempty"`

	PVE       bool     `json:"pve"`        // a Proxmox VE node
	CloudInit string   `json:"cloud_init"` // "", cloudinit, preserve
	Zones     []string `json:"zones"`
	Tools     []string `json:"tools"`
}

// ParseTimeHost reads what TimeHostScript printed.
func ParseTimeHost(out string) (TimeHost, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return TimeHost{}, fmt.Errorf("server không trả lời đủ (%s)", lastLine(out))
	}
	th := TimeHost{
		Init: first(sec["init"]), Hostname: first(sec["host"]), Static: first(sec["static"]), Pretty: first(sec["pretty"]),
		FQDN: first(sec["fqdn"]), Timezone: first(sec["tz"]), PVE: first(sec["pve"]) == "yes", CloudInit: first(sec["cloud"]),
		Hosts: []string{}, Servers: []string{}, Zones: []string{}, Tools: []string{},
	}
	if th.FQDN == th.Hostname {
		th.FQDN = ""
	}
	if now := sec["now"]; len(now) > 0 {
		th.Now, _ = strconv.ParseInt(strings.TrimSpace(now[0]), 10, 64)
		if len(now) > 1 {
			th.Local = strings.TrimSpace(now[1])
		}
	}
	short, _, _ := strings.Cut(th.Hostname, ".")
	for _, l := range sec["hosts"] {
		f := strings.Fields(l)
		for _, n := range f[min(1, len(f)):] {
			if n == th.Hostname || n == short || (th.FQDN != "" && n == th.FQDN) {
				th.Hosts = append(th.Hosts, strings.Join(f, " "))
				break
			}
		}
	}
	for _, l := range sec["timedatectl"] {
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		switch k {
		case "System clock synchronized", "NTP synchronized":
			th.Synced = v
		case "RTC in local TZ":
			th.RTCLocal = v == "yes"
		}
	}
	for _, f := range strings.Fields(first(sec["ntp"])) {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "kind":
			th.NTPKind = v
		case "svc":
			th.NTPService = v
		case "running":
			th.NTPRunning = v == "yes"
		}
	}
	for _, l := range sec["ntp"] {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "enabled="); ok {
			th.NTPEnabled = v
		}
	}
	for _, l := range sec["servers"] {
		if l = strings.TrimSpace(l); l != "" {
			th.Servers = append(th.Servers, l)
		}
	}
	th.SyncDetail = strings.TrimSpace(strings.Join(sec["sync"], "\n"))
	if th.Synced == "" && th.NTPKind == "chrony" && th.SyncDetail != "" {
		th.Synced = "no"
		for _, l := range sec["sync"] {
			if strings.HasPrefix(l, "Leap status") && strings.Contains(l, "Normal") {
				th.Synced = "yes"
			}
		}
	}
	for _, z := range sec["zones"] {
		if z = strings.TrimSpace(z); z != "" {
			th.Zones = append(th.Zones, z)
		}
	}
	for _, t := range sec["tools"] {
		if t = strings.TrimSpace(t); t != "" {
			th.Tools = append(th.Tools, t)
		}
	}
	return th, nil
}

var (
	hostLabel  = `[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?`
	hostnameRE = regexp.MustCompile(`^` + hostLabel + `(\.` + hostLabel + `)*$`)
	zoneRE     = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+){0,2}$`)
)

// CheckHostname validates a new hostname (RFC 1123).
func CheckHostname(n string) error {
	if l := strings.ToLower(n); l == "localhost" || strings.HasPrefix(l, "localhost.") {
		return errors.New("không đặt hostname là localhost")
	}
	if len(n) > 253 || !hostnameRE.MatchString(n) {
		return fmt.Errorf("hostname không hợp lệ: %q (chỉ chữ, số, dấu gạch ngang và dấu chấm; không bắt đầu hay kết thúc bằng gạch ngang)", n)
	}
	return nil
}

// tsHead starts every action script.
const tsHead = `PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
has() { command -v "$1" >/dev/null 2>&1; }
sd=; [ -d /run/systemd/system ] && sd=1
`

// svcHelpers start, stop, enable and disable a service on systemd,
// OpenRC or SysV.
const svcHelpers = `svc_do() { # action service
  if [ -n "$sd" ]; then
    case $1 in on) systemctl enable --now "$2";; off) systemctl disable --now "$2";; restart) systemctl restart "$2";; esac
  elif has rc-service; then
    case $1 in on) rc-update add "$2" default; rc-service "$2" start || return 1;; off) rc-service "$2" stop; rc-update del "$2" default;; restart) rc-service "$2" restart;; esac
  else
    case $1 in
    on) service "$2" start || return 1; if has update-rc.d; then update-rc.d "$2" enable; elif has chkconfig; then chkconfig "$2" on; fi;;
    off) service "$2" stop; if has update-rc.d; then update-rc.d "$2" disable; elif has chkconfig; then chkconfig "$2" off; fi;;
    restart) service "$2" restart;;
    esac
  fi
}
`

// SetHostnameScript renames the host: /etc/hosts first (so sudo still
// resolves it), then hostnamectl, or /etc/hostname and hostname.
func SetHostnameScript(th *TimeHost, name string) (string, error) {
	if err := CheckHostname(name); err != nil {
		return "", err
	}
	if th.PVE {
		return "", errors.New("đây là node Proxmox VE: đổi hostname làm hỏng node và cụm (chứng chỉ, /etc/pve). Làm theo hướng dẫn của Proxmox, không đổi ở đây")
	}
	old := th.Hostname
	if old != "" && CheckHostname(old) != nil {
		old = "" // odd: leave /etc/hosts alone
	}
	short, _, _ := strings.Cut(name, ".")
	oldShort, _, _ := strings.Cut(old, ".")
	s := tsHead + "n=" + shq(name) + "\nns=" + shq(short) + "\n" +
		"cp -p /etc/hosts /etc/hosts.bak || exit 1\n" +
		"undo() { cat /etc/hosts.bak > /etc/hosts; echo \"Không đổi được hostname; /etc/hosts đã trả lại như cũ.\"; exit 1; }\n"
	if oldShort != "" && oldShort != short {
		re := strings.ReplaceAll(oldShort, ".", `\.`)
		s += `if grep -Eq '^[[:space:]]*(127\.|::1)[^#]*[[:space:]]` + re + `([[:space:].]|$)' /etc/hosts; then
  sed -E '/^[[:space:]]*(127\.|::1)/ s/([[:space:]])` + re + `([[:space:].]|$)/\1'"$ns"'\2/g' /etc/hosts.bak > /etc/hosts || undo
  echo "Đã đổi tên trong /etc/hosts (bản cũ: /etc/hosts.bak)."
fi
`
	}
	s += `if ! grep -Eq "^[^#]*[[:space:]]$ns([[:space:].]|\$)" /etc/hosts; then
  printf '127.0.1.1\t%s\n' "$ns" >> /etc/hosts || undo
  echo "Đã thêm '127.0.1.1 $ns' vào /etc/hosts để tên mới phân giải được."
fi
if [ -n "$sd" ] && has hostnamectl; then
  hostnamectl set-hostname "$n" || undo
else
  echo "$n" > /etc/hostname || undo
  [ -f /etc/HOSTNAME ] && echo "$n" > /etc/HOSTNAME
  hostname "$n" || undo
fi
echo "Hostname bây giờ: $(hostname)"
`
	return s, nil
}

// SetTimezoneScript sets the time zone.
func SetTimezoneScript(zone string) (string, error) {
	if !zoneRE.MatchString(zone) || strings.Contains(zone, "..") {
		return "", fmt.Errorf("múi giờ không hợp lệ: %q", zone)
	}
	return tsHead + "z=" + shq(zone) + `
if [ ! -f "/usr/share/zoneinfo/$z" ]; then echo "Server không có múi giờ $z (thiếu gói tzdata?)"; exit 1; fi
if [ -n "$sd" ] && has timedatectl; then
  timedatectl set-timezone "$z" || exit 1
else
  ln -sf "/usr/share/zoneinfo/$z" /etc/localtime || exit 1
  if [ -f /etc/timezone ] || [ -d /etc/apk ]; then echo "$z" > /etc/timezone; fi
  [ -f /etc/sysconfig/clock ] && sed -i "s|^ZONE=.*|ZONE=\"$z\"|" /etc/sysconfig/clock
fi
echo "Giờ server bây giờ: $(date '+%Y-%m-%d %H:%M:%S %Z (%z)')"
`, nil
}

// SetNTPScript turns time synchronisation on or off.
func SetNTPScript(th *TimeHost, on bool) (string, error) {
	if th.NTPService == "" {
		if !on {
			return "", errors.New("server không có dịch vụ đồng bộ giờ nào đang chạy")
		}
		return "", errors.New("server chưa cài dịch vụ đồng bộ giờ: cài gói chrony (apt/dnf/zypper install chrony, apk add chrony) rồi đọc lại. Server không ra được Internet thì bật Internet cho server trước")
	}
	act := "off"
	if on {
		act = "on"
	}
	s := tsHead + svcHelpers + "svc=" + shq(th.NTPService) + "\nsvc_do " + act + " \"$svc\" || exit 1\n"
	if on {
		// systemctl says yes to a unit whose conditions keep it from starting.
		s += `sleep 1
if [ -n "$sd" ] && ! systemctl is-active --quiet "$svc"; then
  echo "$svc không chạy được:"; systemctl status "$svc" --no-pager -n 5 2>&1 | tail -n 8; exit 1
fi
`
	}
	return s, nil
}

// The servers block a plan adds to an NTP configuration file, and the
// mark on the lines it turned off.
const (
	ntpBegin = "# BEGIN ntp-servers"
	ntpEnd   = "# END ntp-servers"
	ntpOff   = "#ntp-servers# "
)

// SetNTPServersScript makes the NTP service use servers ([]: back to the
// distro's own). The servers that were there are commented out with a
// mark, so that they come back with [].
func SetNTPServersScript(th *TimeHost, servers []string) (string, error) {
	if len(servers) > 8 {
		return "", errors.New("tối đa 8 máy chủ NTP")
	}
	for _, s := range servers {
		if err := CheckHost(s); err != nil {
			return "", err
		}
	}
	list := strings.Join(servers, " ")
	s := tsHead + svcHelpers + "svc=" + shq(th.NTPService) + "\nlist=" + shq(list) + "\n"
	// edit_conf file directive [extra]: drop the old block, restore marked
	// lines, then (with servers) mark the active ones and, in the main
	// file, append a new block. Extra files (included ones) only get their
	// lines marked, and are left alone when they have nothing to change.
	s += `edit_conf() {
  f=$1; d=$2
  if [ -n "$3" ] && ! grep -Eq '^(` + ntpOff + `)?[[:space:]]*(server|servers|pool|peer)[[:space:]]' "$f"; then return 0; fi
  cp -p "$f" "$f.bak" || return 1
  sed -i -e '/^` + ntpBegin + `$/,/^` + ntpEnd + `$/d' -e 's/^` + ntpOff + `//' "$f"
  if [ -n "$list" ]; then
    sed -i -E 's/^([[:space:]]*(server|servers|pool|peer)[[:space:]])/` + ntpOff + `\1/' "$f"
    [ -z "$3" ] && { echo "` + ntpBegin + `"; for h in $list; do echo "$d $h iburst"; done; echo "` + ntpEnd + `"; } >> "$f"
  fi
  echo "Đã sửa $f (bản cũ: $f.bak)."
}
`
	switch th.NTPKind {
	case "chrony":
		s += `f=; for c in /etc/chrony/chrony.conf /etc/chrony.conf; do [ -f "$c" ] && { f=$c; break; }; done
[ -n "$f" ] || { echo "Không thấy file cấu hình chrony."; exit 1; }
edit_conf "$f" server || exit 1
for x in /etc/chrony.d/*.conf /etc/chrony/conf.d/*.conf /etc/chrony/sources.d/*.sources; do [ -f "$x" ] && { edit_conf "$x" server extra || exit 1; }; done
`
	case "ntpd":
		s += `f=; for c in /etc/ntpsec/ntp.conf /etc/ntp.conf; do [ -f "$c" ] && { f=$c; break; }; done
[ -n "$f" ] || { echo "Không thấy file cấu hình ntpd."; exit 1; }
edit_conf "$f" server || exit 1
`
	case "timesyncd":
		s += `d=/etc/systemd/timesyncd.conf.d
if [ -n "$list" ]; then
  mkdir -p "$d" && printf '[Time]\nNTP=%s\n' "$list" > "$d/ntp-servers.conf" || exit 1
  echo "Đã ghi $d/ntp-servers.conf."
else
  rm -f "$d/ntp-servers.conf"; echo "Đã bỏ $d/ntp-servers.conf."
fi
`
	case "busybox":
		s += `f=/etc/conf.d/ntpd
[ -f "$f" ] || { echo "Không thấy $f."; exit 1; }
cp -p "$f" "$f.bak"
if [ -n "$list" ]; then o="-N"; for h in $list; do o="$o -p $h"; done; else o="-N -p pool.ntp.org"; fi
if grep -q '^NTPD_OPTS=' "$f"; then sed -i "s|^NTPD_OPTS=.*|NTPD_OPTS=\"$o\"|" "$f"; else echo "NTPD_OPTS=\"$o\"" >> "$f"; fi
echo "Đã sửa $f (bản cũ: $f.bak)."
`
	case "":
		return "", errors.New("server chưa cài dịch vụ đồng bộ giờ: cài gói chrony trước")
	default:
		return "", fmt.Errorf("công cụ chưa đặt được máy chủ cho %s: sửa tay file cấu hình", th.NTPKind)
	}
	s += `if [ -n "$sd" ] && systemctl is-active --quiet "$svc" 2>/dev/null || { [ -z "$sd" ] && pidof chronyd ntpd >/dev/null 2>&1; }; then
  svc_do restart "$svc" && echo "Đã khởi động lại $svc."
fi
`
	return s, nil
}

// SyncNowScript asks the NTP service to correct the clock now.
func SyncNowScript(th *TimeHost) (string, error) {
	if !th.NTPRunning {
		return "", errors.New("dịch vụ đồng bộ giờ đang tắt: bật nó trước")
	}
	s := tsHead + svcHelpers + "svc=" + shq(th.NTPService) + "\n"
	switch th.NTPKind {
	case "chrony":
		s += "chronyc -a 'burst 4/4' >/dev/null 2>&1; sleep 6; chronyc -a makestep; echo; chronyc -n tracking\n"
	case "timesyncd":
		s += "systemctl restart systemd-timesyncd; sleep 5; timedatectl timesync-status 2>/dev/null || timedatectl status\n"
	case "ntpd", "busybox", "openntpd":
		s += "svc_do restart \"$svc\"; sleep 5; if has ntpq; then ntpq -pn; fi\n"
	default:
		return "", errors.New("không rõ dịch vụ đồng bộ giờ")
	}
	return s + "date '+Giờ server: %Y-%m-%d %H:%M:%S %Z'\n", nil
}

// SetClockScript sets the clock to t (the laptop's time), for servers with
// no time source; the hardware clock follows where there is one.
func SetClockScript(th *TimeHost, t time.Time) (string, error) {
	if t.Year() < 2020 || t.Year() > 2100 {
		return "", errors.New("giờ không hợp lệ")
	}
	u := t.UTC().Format("2006-01-02 15:04:05")
	// BusyBox date says it failed but exits 0.
	s := tsHead + `if ! o=$(date -u -s '` + u + `' 2>&1) || echo "$o" | grep -qi "can't\|cannot\|not permitted"; then echo "$o"; exit 1; fi
if has hwclock; then if hwclock --systohc 2>/dev/null || hwclock -w 2>/dev/null; then echo "Đã ghi giờ vào đồng hồ phần cứng."; fi; fi
`
	if th.NTPRunning {
		s += "echo \"Lưu ý: dịch vụ đồng bộ giờ đang chạy và sẽ chỉnh lại theo máy chủ NTP.\"\n"
	}
	return s + "date '+Giờ server bây giờ: %Y-%m-%d %H:%M:%S %Z'\n", nil
}
