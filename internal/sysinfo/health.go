// Package sysinfo reads a Linux server's state for the desktop app's
// tools: the health overview and the systemd services with their logs.
// The server side is plain shell, sent over SSH; parsing and judging
// happen here, so they are tested without a server.
package sysinfo

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// HealthScript gathers the overview. It runs as the logged-in user: all
// of it is readable without root. It keeps to what every Linux has, GNU
// or BusyBox, with or without systemd: /proc, POSIX sh, sed, awk, sort,
// df -P. Sections start with "@@name".
const HealthScript = `export LC_ALL=C
T=; timeout 5 true 2>/dev/null && T="timeout 5"
echo @@host; hostname 2>/dev/null || cat /proc/sys/kernel/hostname
echo @@os
if [ -r /etc/os-release ]; then ( . /etc/os-release; echo "${PRETTY_NAME:-$NAME $VERSION}" )
elif [ -r /etc/redhat-release ]; then head -n1 /etc/redhat-release
elif [ -r /etc/slackware-version ]; then head -n1 /etc/slackware-version
elif [ -r /etc/alpine-release ]; then echo "Alpine Linux $(cat /etc/alpine-release)"
else echo Linux; fi
echo @@kernel; uname -r
echo @@uptime; cat /proc/uptime
echo @@load; cat /proc/loadavg
echo @@cpu; nproc 2>/dev/null || grep -c '^processor' /proc/cpuinfo
grep -i -m1 -E '^(model name|cpu model|hardware|processor[[:space:]]*:[[:space:]]*[a-z])' /proc/cpuinfo
pt() { cat /proc/[0-9]*/stat 2>/dev/null | sed 's/^\([0-9]*\) .*) /\1 /' | awk '{print $1, $13+$14, $23}'; }
echo @@stat; head -n1 /proc/stat
P1=$(pt); sleep 1
head -n1 /proc/stat
P2=$(pt)
D=$(P1="$P1" P2="$P2" awk 'BEGIN {
  n = split(ENVIRON["P1"], a, "\n"); for (i = 1; i <= n; i++) { split(a[i], b, " "); t[b[1]] = b[2] }
  n = split(ENVIRON["P2"], a, "\n"); for (i = 1; i <= n; i++) { split(a[i], b, " "); if (b[1] == "") continue
    print b[1], (b[1] in t) ? b[2] - t[b[1]] : 0, b[3] } }')
row() { while read p c r; do
  [ -r "/proc/$p/status" ] || continue
  u=$(awk '/^Uid:/ {print $2; exit}' "/proc/$p/status" 2>/dev/null)
  n=$(awk -F: -v u="$u" '$3 == u {print $1; exit}' /etc/passwd 2>/dev/null)
  k=$(awk '/^VmRSS:/ {print $2; exit}' "/proc/$p/status" 2>/dev/null)
  a=$(tr '\000' ' ' < "/proc/$p/cmdline" 2>/dev/null | cut -c1-300)
  [ -n "$a" ] || a="[$(cat "/proc/$p/comm" 2>/dev/null)]"
  echo "$p ${n:-$u} $c ${k:-0} $a"
done; }
echo @@pscpu; echo "$D" | sort -k2,2nr | head -n 8 | row
echo @@psmem; echo "$D" | sort -k3,3nr | head -n 8 | row
echo @@mem; cat /proc/meminfo
echo @@df; $T df -Pk 2>/dev/null
echo @@dfi; $T df -Pi 2>/dev/null || $T df -i 2>/dev/null
echo @@mounts; cat /proc/mounts
echo @@failed
if [ -d /run/systemd/system ] && command -v systemctl >/dev/null 2>&1; then systemctl --failed --type=service --no-legend --no-pager 2>/dev/null
elif command -v rc-status >/dev/null 2>&1; then rc-status --crashed 2>/dev/null
fi
echo @@time
if timedatectl show >/dev/null 2>&1; then timedatectl show
elif timedatectl status >/dev/null 2>&1; then timedatectl status
else
  z=$(readlink /etc/localtime 2>/dev/null | sed -n 's|.*zoneinfo/||p')
  [ -n "$z" ] || z=$(cat /etc/timezone 2>/dev/null)
  echo "Timezone=${z:-$(date +%Z)}"
  if command -v chronyc >/dev/null 2>&1 && chronyc -n tracking >/dev/null 2>&1; then
    echo NTP=yes; chronyc -n tracking | grep -q '^Leap status *: *Normal' && echo NTPSynchronized=yes || echo NTPSynchronized=no
  elif command -v ntpstat >/dev/null 2>&1; then
    ntpstat >/dev/null 2>&1; r=$?; [ $r -lt 2 ] && echo NTP=yes; [ $r -eq 0 ] && echo NTPSynchronized=yes; [ $r -eq 1 ] && echo NTPSynchronized=no
  elif pidof ntpd chronyd openntpd >/dev/null 2>&1; then echo NTP=yes
  fi
fi
date +%s
echo @@reboot
if [ -f /var/run/reboot-required ] || [ -f /run/reboot-required ] || [ -f /run/reboot-needed ]; then echo yes
elif command -v needs-restarting >/dev/null 2>&1; then $T needs-restarting -r >/dev/null 2>&1; [ $? -eq 1 ] && echo yes
elif [ -n "$(ls /lib/modules 2>/dev/null)" ] && [ ! -d "/lib/modules/$(uname -r)" ] && [ ! -d "/usr/lib/modules/$(uname -r)" ]; then echo yes
fi
echo @@who; who 2>/dev/null | wc -l
echo @@end
`

// Health is a server's state at a glance.
type Health struct {
	Host     string     `json:"host"`
	OS       string     `json:"os"`
	Kernel   string     `json:"kernel"`
	Uptime   int64      `json:"uptime"` // seconds
	Load     [3]float64 `json:"load"`
	CPUs     int        `json:"cpus"`
	CPUModel string     `json:"cpu_model"`
	CPUUse   float64    `json:"cpu_use"` // percent, over one second

	MemTotal     int64 `json:"mem_total"` // bytes
	MemAvailable int64 `json:"mem_available"`
	SwapTotal    int64 `json:"swap_total"`
	SwapFree     int64 `json:"swap_free"`

	Disks  []Disk `json:"disks"`
	TopCPU []Proc `json:"top_cpu"`
	TopMem []Proc `json:"top_mem"`
	Failed []Unit `json:"failed"`

	Timezone   string `json:"timezone"`
	TimeSynced bool   `json:"time_synced"`
	NTP        bool   `json:"ntp"`        // a time sync service is on
	TimeKnown  bool   `json:"time_known"` // timedatectl answered
	Now        int64  `json:"now"`        // server clock, unix seconds

	RebootRequired bool `json:"reboot_required"`
	Sessions       int  `json:"sessions"` // people logged in

	ticks int64 // /proc/stat ticks over the CPU sample, all CPUs

	// Warnings are what deserves a look, worst first.
	Warnings []Warning `json:"warnings"`
}

// Disk is a mounted filesystem.
type Disk struct {
	Mount     string `json:"mount"`
	Device    string `json:"device"`
	Type      string `json:"type"`
	Size      int64  `json:"size"`
	Used      int64  `json:"used"`
	Avail     int64  `json:"avail"`
	InodesPct int    `json:"inodes_pct"` // -1: not known
}

// UsedPct is how full the disk is, as df counts it.
func (d Disk) UsedPct() int {
	if d.Used+d.Avail == 0 {
		return 0
	}
	return int((d.Used*100 + d.Used + d.Avail - 1) / (d.Used + d.Avail))
}

// Proc is a running process.
type Proc struct {
	PID  int     `json:"pid"`
	User string  `json:"user"`
	CPU  float64 `json:"cpu"` // percent of one CPU
	Mem  float64 `json:"mem"` // percent of RAM
	RSS  int64   `json:"rss"` // bytes
	Cmd  string  `json:"cmd"`
}

// Unit is a systemd unit in a list.
type Unit struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Warning is something in the overview worth acting on.
type Warning struct {
	Level string `json:"level"` // "err" or "warn"
	Text  string `json:"text"`
}

func sections(out string) map[string][]string {
	sec := map[string][]string{}
	cur := ""
	for _, l := range strings.Split(strings.ReplaceAll(out, "\r", ""), "\n") {
		if name, ok := strings.CutPrefix(l, "@@"); ok && !strings.ContainsAny(name, " \t") {
			cur = name
			if _, seen := sec[cur]; !seen {
				sec[cur] = nil
			}
			continue
		}
		if cur != "" {
			sec[cur] = append(sec[cur], l)
		}
	}
	return sec
}

func first(l []string) string {
	for _, s := range l {
		if s = strings.TrimSpace(s); s != "" {
			return s
		}
	}
	return ""
}

// ParseHealth reads what HealthScript printed.
func ParseHealth(out string) (Health, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return Health{}, fmt.Errorf("server không trả lời đủ (%s)", lastLine(out))
	}
	h := Health{Host: first(sec["host"]), OS: first(sec["os"]), Kernel: first(sec["kernel"])}
	if f := strings.Fields(first(sec["uptime"])); len(f) > 0 {
		v, _ := strconv.ParseFloat(f[0], 64)
		h.Uptime = int64(v)
	}
	if f := strings.Fields(first(sec["load"])); len(f) >= 3 {
		for i := range 3 {
			h.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	for _, l := range sec["cpu"] {
		l = strings.TrimSpace(l)
		if n, err := strconv.Atoi(l); err == nil {
			h.CPUs = n
		} else if _, v, ok := strings.Cut(l, ":"); ok {
			h.CPUModel = strings.Join(strings.Fields(v), " ")
		}
	}
	h.CPUUse, h.ticks = cpuUse(sec["stat"])
	mem := map[string]int64{}
	for _, l := range sec["mem"] {
		k, v, ok := strings.Cut(l, ":")
		if f := strings.Fields(v); ok && len(f) > 0 {
			n, _ := strconv.ParseInt(f[0], 10, 64)
			mem[k] = n * 1024
		}
	}
	h.MemTotal, h.SwapTotal, h.SwapFree = mem["MemTotal"], mem["SwapTotal"], mem["SwapFree"]
	h.MemAvailable = mem["MemAvailable"]
	if _, ok := mem["MemAvailable"]; !ok { // kernels before 3.14
		h.MemAvailable = mem["MemFree"] + mem["Buffers"] + mem["Cached"]
	}
	h.Disks = parseDisks(sec["df"], sec["dfi"], sec["mounts"])
	h.TopCPU = h.parseProcs(sec["pscpu"])
	h.TopMem = h.parseProcs(sec["psmem"])
	for _, l := range sec["failed"] {
		f := strings.Fields(strings.TrimLeft(strings.TrimSpace(l), "●* "))
		if len(f) == 0 {
			continue
		}
		u := Unit{Name: f[0]}
		if len(f) > 4 {
			u.Description = strings.Join(f[4:], " ")
		}
		h.Failed = append(h.Failed, u)
	}
	for _, l := range sec["time"] {
		l = strings.TrimSpace(l)
		if n, err := strconv.ParseInt(l, 10, 64); err == nil {
			h.Now = n
			continue
		}
		// timedatectl show (k=v), timedatectl status of any systemd
		// ("k: v"), or the fallback's k=v.
		k, v, ok := strings.Cut(l, "=")
		if !ok {
			k, v, _ = strings.Cut(l, ":")
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "Timezone", "Time zone":
			h.Timezone, _, _ = strings.Cut(v, " ")
		case "NTPSynchronized", "NTP synchronized", "System clock synchronized":
			h.TimeSynced, h.TimeKnown = v == "yes", true
		case "NTP", "NTP enabled", "Network time on":
			h.NTP = v == "yes"
		case "NTP service":
			h.NTP = v == "active"
		}
	}

	h.RebootRequired = first(sec["reboot"]) == "yes"
	h.Sessions, _ = strconv.Atoi(first(sec["who"]))
	h.Warnings = judge(&h)
	return h, nil
}

// cpuUse compares two "cpu" lines of /proc/stat taken a second apart: the
// busy share, and the ticks that passed over all CPUs.
func cpuUse(l []string) (float64, int64) {
	var s [][]int64
	for _, line := range l {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "cpu" {
			continue
		}
		var v []int64
		for _, x := range f[1:] {
			n, _ := strconv.ParseInt(x, 10, 64)
			v = append(v, n)
		}
		s = append(s, v)
	}
	if len(s) < 2 {
		return 0, 0
	}
	total := func(v []int64) (all, idle int64) {
		for i, n := range v {
			if i >= 8 { // guest time is counted in user already
				break
			}
			all += n
		}
		idle = v[3]
		if len(v) > 4 {
			idle += v[4] // iowait
		}
		return
	}
	a1, i1 := total(s[0])
	a2, i2 := total(s[1])
	if a2 <= a1 {
		return 0, 0
	}
	return float64((a2-a1)-(i2-i1)) * 100 / float64(a2-a1), a2 - a1
}

// pseudoFS are filesystems that hold no disk space worth watching.
var pseudoFS = map[string]bool{
	"tmpfs": true, "devtmpfs": true, "squashfs": true, "overlay": true, "proc": true, "sysfs": true, "cgroup": true,
	"cgroup2": true, "devpts": true, "mqueue": true, "debugfs": true, "tracefs": true, "securityfs": true, "pstore": true,
	"bpf": true, "autofs": true, "hugetlbfs": true, "configfs": true, "fusectl": true, "binfmt_misc": true, "efivarfs": true,
	"nsfs": true, "rpc_pipefs": true, "nfsd": true, "ramfs": true, "fuse.lxcfs": true, "fuse.gvfsd-fuse": true,
	"fuse.portal": true, "selinuxfs": true, "devfs": true, "shm": true, "none": true, "iso9660": true, "zram": true,
}

// unescapeMount undoes /proc/mounts' octal escapes (\040 for a space).
func unescapeMount(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// parseDisks reads df -Pk, df -Pi and /proc/mounts for the types.
func parseDisks(df, dfi, mounts []string) []Disk {
	types := map[string]string{}
	for _, l := range mounts {
		if f := strings.Fields(l); len(f) >= 3 {
			types[unescapeMount(f[1])] = f[2]
		}
	}
	inodes := map[string]int{}
	for _, l := range dfi {
		f := strings.Fields(l)
		if len(f) >= 6 && f[0] != "Filesystem" {
			if p, err := strconv.Atoi(strings.TrimSuffix(f[4], "%")); err == nil {
				inodes[strings.Join(f[5:], " ")] = p
			}
		}
	}
	var out []Disk
	seen := map[string]bool{}
	for _, l := range df {
		f := strings.Fields(l)
		if len(f) < 6 || f[0] == "Filesystem" {
			continue
		}
		d := Disk{Device: f[0], Mount: strings.Join(f[5:], " "), InodesPct: -1}
		d.Type = types[d.Mount]
		if seen[d.Mount] || seen[d.Device] || (pseudoFS[d.Type] && !(d.Type == "overlay" && d.Mount == "/")) {
			continue // a container's root is its disk
		}
		d.Size, _ = strconv.ParseInt(f[1], 10, 64)
		d.Used, _ = strconv.ParseInt(f[2], 10, 64)
		d.Avail, _ = strconv.ParseInt(f[3], 10, 64)
		if d.Size == 0 {
			continue
		}
		d.Size, d.Used, d.Avail = d.Size*1024, d.Used*1024, d.Avail*1024
		if p, ok := inodes[d.Mount]; ok {
			d.InodesPct = p
		}
		seen[d.Mount] = true
		if strings.HasPrefix(d.Device, "/dev/") {
			seen[d.Device] = true // bind mounts and subvolumes: the same space
		}
		out = append(out, d)
	}
	return out
}

// parseProcs reads "pid user ticks rss-kB command" lines: ticks of CPU
// the process used while /proc/stat counted h.ticks over all CPUs.
func (h *Health) parseProcs(l []string) []Proc {
	var out []Proc
	for _, line := range l {
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		p := Proc{User: f[1]}
		p.PID, _ = strconv.Atoi(f[0])
		ticks, _ := strconv.ParseFloat(f[2], 64)
		if h.ticks > 0 && h.CPUs > 0 && ticks > 0 {
			p.CPU = ticks * 100 * float64(h.CPUs) / float64(h.ticks)
		}
		rss, _ := strconv.ParseInt(f[3], 10, 64)
		p.RSS = rss * 1024
		if h.MemTotal > 0 {
			p.Mem = float64(p.RSS) * 100 / float64(h.MemTotal)
		}
		p.Cmd = strings.Join(f[4:], " ")
		if len(p.Cmd) > 160 {
			p.Cmd = p.Cmd[:160] + "…"
		}
		out = append(out, p)
	}
	return out
}

// judge lists what deserves a look.
func judge(h *Health) []Warning {
	var errs, warns []Warning
	add := func(err bool, format string, a ...any) {
		w := Warning{Level: "warn", Text: fmt.Sprintf(format, a...)}
		if err {
			w.Level = "err"
			errs = append(errs, w)
		} else {
			warns = append(warns, w)
		}
	}
	for _, d := range h.Disks {
		if p := d.UsedPct(); p >= 80 {
			add(p >= 90, "Ổ %s đã dùng %d%% (còn %s)", d.Mount, p, Bytes(d.Avail))
		}
		if d.InodesPct >= 80 {
			add(d.InodesPct >= 90, "Ổ %s đã dùng %d%% inode: tạo thêm file sẽ lỗi dù còn dung lượng", d.Mount, d.InodesPct)
		}
	}
	if h.MemTotal > 0 {
		if p := h.MemAvailable * 100 / h.MemTotal; p < 15 {
			add(p < 5, "RAM chỉ còn %d%% (%s)", p, Bytes(h.MemAvailable))
		}
	}
	if h.SwapTotal > 0 {
		if p := (h.SwapTotal - h.SwapFree) * 100 / h.SwapTotal; p >= 50 {
			add(p >= 80, "Swap đã dùng %d%%", p)
		}
	}
	if h.CPUs > 0 && h.Load[1] > float64(h.CPUs) {
		add(h.Load[1] > 2*float64(h.CPUs), "Load trung bình 5 phút %.2f, cao hơn số CPU (%d)", h.Load[1], h.CPUs)
	}
	if n := len(h.Failed); n > 0 {
		names := make([]string, 0, n)
		for _, u := range h.Failed {
			names = append(names, u.Name)
		}
		add(true, "%d service lỗi: %s", n, strings.Join(names, ", "))
	}
	if h.TimeKnown && !h.TimeSynced {
		if h.NTP {
			add(false, "Đồng hồ chưa đồng bộ NTP")
		} else {
			add(false, "Đồng bộ giờ (NTP) đang tắt")
		}
	}
	if h.RebootRequired {
		add(false, "Server cần khởi động lại để dùng bản cập nhật đã cài")
	}
	return slices.Concat(errs, warns)
}

// Bytes formats a size for people: 1.5 GB.
func Bytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB", "PB"} {
		v /= 1024
		if v < 1024 || u == "PB" {
			if v < 10 {
				return fmt.Sprintf("%.1f %s", v, u)
			}
			return fmt.Sprintf("%.0f %s", v, u)
		}
	}
	return ""
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}
