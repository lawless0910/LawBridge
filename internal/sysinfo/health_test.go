package sysinfo

import (
	"strings"
	"testing"
)

const healthOut = `@@host
web01
@@os
Ubuntu 24.04.1 LTS
@@kernel
6.8.0-45-generic
@@uptime
356400.12 700000.50
@@load
2.10 4.50 3.00 2/321 12345
@@cpu
2
model name	: Intel(R) Xeon(R)   CPU E5-2680 v4 @ 2.40GHz
@@stat
cpu  100 0 100 700 100 0 0 0 0 0
cpu  150 0 150 750 150 0 0 0 0 0
@@mem
MemTotal:        4000000 kB
MemFree:          100000 kB
MemAvailable:     400000 kB
SwapTotal:       1000000 kB
SwapFree:         400000 kB
@@df
Filesystem     1024-blocks       Used   Available Capacity Mounted on
/dev/sda2        97656250   89843750     7812500      92% /
/dev/sdb1       488281250    9765625   478515625       3% /data dir
/dev/sdb1       488281250    9765625   478515625       3% /srv/bind
tmpfs              1000000          0     1000000       0% /run
/dev/loop0              0          0           0       -  /snap/x
@@dfi
Filesystem      Inodes  IUsed   IFree IUse% Mounted on
/dev/sda2      6000000 300000 5700000    5% /
/dev/sdb1      1000000 850000  150000   85% /data dir
@@mounts
/dev/sda2 / ext4 rw 0 0
/dev/sdb1 /data\040dir xfs rw 0 0
/dev/sdb1 /srv/bind xfs rw 0 0
tmpfs /run tmpfs rw 0 0
/dev/loop0 /snap/x squashfs ro 0 0
@@pscpu
812 mysql 111 820000 /usr/sbin/mysqld --defaults-file=/etc/my.cnf
1 root 0 12000 /sbin/init splash
@@psmem
812 mysql 111 820000 /usr/sbin/mysqld --defaults-file=/etc/my.cnf
@@failed
● nginx.service loaded failed failed A high performance web server
cron.service    loaded failed failed Regular background program processing daemon
@@time
Timezone=Asia/Ho_Chi_Minh
LocalRTC=no
CanNTP=yes
NTP=yes
NTPSynchronized=no
1765790000
@@reboot
yes
@@who
3
@@end
`

func TestParseHealth(t *testing.T) {
	h, err := ParseHealth(healthOut)
	if err != nil {
		t.Fatal(err)
	}
	if h.Host != "web01" || h.OS != "Ubuntu 24.04.1 LTS" || h.Kernel != "6.8.0-45-generic" {
		t.Errorf("names: %+v", h)
	}
	if h.Uptime != 356400 || h.Load != [3]float64{2.10, 4.50, 3.00} || h.CPUs != 2 {
		t.Errorf("uptime %d load %v cpus %d", h.Uptime, h.Load, h.CPUs)
	}
	if h.CPUModel != "Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz" {
		t.Errorf("model %q", h.CPUModel)
	}
	// 200 ticks passed, 100 of them idle or iowait.
	if h.CPUUse != 50 {
		t.Errorf("cpu use %v", h.CPUUse)
	}
	if h.MemTotal != 4000000*1024 || h.MemAvailable != 400000*1024 || h.SwapFree != 400000*1024 {
		t.Errorf("mem %+v", h)
	}
	if len(h.Disks) != 2 {
		t.Fatalf("disks %+v", h.Disks)
	}
	d := h.Disks[1]
	if d.Mount != "/data dir" || d.Type != "xfs" || d.InodesPct != 85 || d.UsedPct() != 2 {
		t.Errorf("disk %+v used %d", d, d.UsedPct())
	}
	if h.Disks[0].UsedPct() != 92 {
		t.Errorf("root used %d", h.Disks[0].UsedPct())
	}
	if len(h.TopCPU) != 2 || h.TopCPU[0].PID != 812 || h.TopCPU[0].RSS != 820000*1024 ||
		h.TopCPU[0].Cmd != "/usr/sbin/mysqld --defaults-file=/etc/my.cnf" || h.TopCPU[1].Cmd != "/sbin/init splash" {
		t.Errorf("procs %+v", h.TopCPU)
	}
	if p := h.TopCPU[0]; p.CPU < 110.9 || p.CPU > 111.1 || p.Mem != 20.5 {
		t.Errorf("mysqld cpu %v mem %v", p.CPU, p.Mem)
	}
	if len(h.Failed) != 2 || h.Failed[0] != (Unit{"nginx.service", "A high performance web server"}) || h.Failed[1].Name != "cron.service" {
		t.Errorf("failed %+v", h.Failed)
	}
	if h.Timezone != "Asia/Ho_Chi_Minh" || h.TimeSynced || !h.NTP || h.Now != 1765790000 {
		t.Errorf("time %+v", h)
	}
	if !h.RebootRequired || h.Sessions != 3 {
		t.Errorf("reboot %v sessions %d", h.RebootRequired, h.Sessions)
	}
	var got []string
	for _, w := range h.Warnings {
		got = append(got, w.Level+": "+w.Text)
	}
	want := []string{
		"err: Ổ / đã dùng 92% (còn 7.5 GB)",
		"err: Load trung bình 5 phút 4.50, cao hơn số CPU (2)",
		"err: 2 service lỗi: nginx.service, cron.service",
		"warn: Ổ /data dir đã dùng 85% inode: tạo thêm file sẽ lỗi dù còn dung lượng",
		"warn: RAM chỉ còn 10% (391 MB)",
		"warn: Swap đã dùng 60%",
		"warn: Đồng hồ chưa đồng bộ NTP",
		"warn: Server cần khởi động lại để dùng bản cập nhật đã cài",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseHealthQuiet(t *testing.T) {
	out := "@@host\nh\n@@mem\nMemTotal: 1000 kB\nMemFree: 900 kB\nMemAvailable: 900 kB\n@@time\nNTP=no\nNTPSynchronized=no\n@@end\n"
	h, err := ParseHealth(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Warnings) != 1 || h.Warnings[0].Text != "Đồng bộ giờ (NTP) đang tắt" {
		t.Errorf("warnings %+v", h.Warnings)
	}
	// A cut-off answer is an error, not an empty overview.
	if _, err := ParseHealth("@@host\nh\nsh: 1: bad\n"); err == nil || !strings.Contains(err.Error(), "sh: 1: bad") {
		t.Errorf("err %v", err)
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 1023: "1023 B", 1536: "1.5 KB", 50 << 20: "50 MB", 3 << 40: "3.0 TB"} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}

// Older systemd prints "timedatectl status"; without systemd the script
// prints k=v from chrony or ntpstat, or nothing about sync at all.
func TestHealthTimeStyles(t *testing.T) {
	for _, c := range []struct {
		time            string
		tz              string
		known, sync, on bool
	}{
		{"      Local time: Mon 2026-12-15 08:00:00 +07\n       Time zone: Asia/Ho_Chi_Minh (+07, +0700)\n     NTP enabled: yes\nNTP synchronized: no\n", "Asia/Ho_Chi_Minh", true, false, true},
		{"System clock synchronized: yes\n              NTP service: active\n                Time zone: Etc/UTC (UTC, +0000)\n", "Etc/UTC", true, true, true},
		{"Timezone=Europe/Berlin\nNTP=yes\nNTPSynchronized=yes\n", "Europe/Berlin", true, true, true},
		{"Timezone=UTC\nNTP=yes\n", "UTC", false, false, true},
	} {
		h, err := ParseHealth("@@time\n" + c.time + "1765790000\n@@end\n")
		if err != nil {
			t.Fatal(err)
		}
		if h.Timezone != c.tz || h.TimeKnown != c.known || h.TimeSynced != c.sync || h.NTP != c.on || h.Now != 1765790000 {
			t.Errorf("%q: %+v", c.time, h)
		}
	}
}
