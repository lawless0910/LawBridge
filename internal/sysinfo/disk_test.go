package sysinfo

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The testdata files are DiskScript's output in privileged containers
// (Docker Desktop's kernel) on a 1 GiB image on a loop device: a GPT with
// p1 ext4 on /mnt/a and p2 an LVM PV in VG datavg, holding data (ext4 on
// /mnt/data), x (XFS on /mnt/x), swap (in use) and spare (ext4, not
// mounted); 173 MB free after p2. disk-ubuntu-grown.txt is the same after
// the image grew to 2 GiB and losetup -c. Docker Desktop's own disks show
// as sda-sde.

func layout(t *testing.T, file string) DiskLayout {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	l, err := ParseDisks(string(b))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestParseDisks(t *testing.T) {
	l := layout(t, "disk-ubuntu.txt")
	if l.OS != "ubuntu debian" || !l.LVM || !l.HasTool("growpart") || l.HasTool("btrfs") || len(l.Version) != 16 {
		t.Fatalf("%q %v %v %q", l.OS, l.LVM, l.Tools, l.Version)
	}
	d := l.Block("loop2")
	if d == nil || d.Kind != KindLoop || d.Size != 1<<30 || d.PTType != "gpt" || d.Rescan != "loop" ||
		!slices.Equal(d.Holders, []string{"loop2p1", "loop2p2"}) {
		t.Fatalf("%+v", d)
	}
	// 1 GiB less the backup GPT and the end of p2 (sector 1742848).
	if want := int64(1<<30 - 33*512 - 1742848*512); d.FreeEnd != want {
		t.Fatalf("free end %d, want %d", d.FreeEnd, want)
	}
	p1, p2 := l.Block("loop2p1"), l.Block("loop2p2")
	if p1.Kind != KindPart || p1.Parent != "loop2" || p1.Number != 1 || p1.Start != 1<<20 || p1.FSType != "ext4" ||
		!slices.Equal(p1.Mounts, []string{"/mnt/a"}) || p1.FSBytes != p1.Size || p1.FSSize == 0 || p1.FreeAfter != 0 {
		t.Fatalf("%+v", p1)
	}
	if p2.VG != "datavg" || p2.FSType != "LVM2_member" || p2.FreeAfter != d.FreeEnd || len(p2.Holders) != 4 {
		t.Fatalf("%+v", p2)
	}
	data := l.Block("dm-0")
	if data.Kind != KindLVM || data.Path != "/dev/mapper/datavg-data" || data.VG != "datavg" || data.LV != "data" ||
		data.FSType != "ext4" || data.Mounts[0] != "/mnt/data" || data.FSBytes != 200<<20 || !slices.Equal(data.Slaves, []string{"loop2p2"}) {
		t.Fatalf("%+v", data)
	}
	if x := l.Block("dm-1"); x.FSType != "xfs" || x.FSBytes == 0 || x.FSSize == 0 {
		t.Fatalf("%+v", x)
	}
	if s := l.Block("dm-2"); !s.Swap || s.LV != "swap" {
		t.Fatalf("%+v", s)
	}
	if s := l.Block("dm-3"); s.Swap || len(s.Mounts) != 0 || s.FSType != "ext4" {
		t.Fatalf("%+v", s)
	}
	if b := l.Block("sdc"); b == nil || !b.Swap || b.Model != "Virtual Disk" || b.Rescan != "scsi" {
		t.Fatalf("%+v", b)
	}
	vg := l.VG("datavg")
	if vg == nil || vg.Free != 104<<20 || vg.Extent != 4<<20 || len(vg.PVs) != 1 || len(vg.LVs) != 4 {
		t.Fatalf("%+v", vg)
	}
	if pv := vg.PVs[0]; pv.Block != "loop2p2" || pv.DevSize != 700<<20 || pv.Size != 696<<20 || pv.PEStart != 1<<20 {
		t.Fatalf("%+v", pv)
	}
	if len(l.Fstab) != 2 || l.Fstab[1] != (FstabEntry{Spec: "/dev/datavg/swap", Mount: "none", Type: "swap", Options: "sw"}) {
		t.Fatalf("%+v", l.Fstab)
	}
	// Disks first, partitions after their disk's name order, LVs last.
	var names []string
	for _, b := range l.Blocks {
		names = append(names, b.Name)
	}
	if i, j := slices.Index(names, "loop2p2"), slices.Index(names, "dm-0"); i < 0 || j < i {
		t.Fatal(names)
	}

	g := layout(t, "disk-ubuntu-grown.txt")
	if b := g.Block("loop2"); b.Size != 2<<30 || g.Block("loop2p2").FreeAfter != b.FreeEnd || b.FreeEnd < 1<<30 {
		t.Fatalf("%+v", b)
	}
	if g.Version == l.Version {
		t.Fatal("the version did not change with the size")
	}
	if again := layout(t, "disk-ubuntu.txt"); again.Version != l.Version {
		t.Fatal("the version is not stable")
	}
}

func TestParseDisksCentOS7(t *testing.T) {
	l := layout(t, "disk-centos7.txt")
	vg := l.VG("c7vg")
	if vg == nil || len(vg.LVs) != 2 || len(vg.PVs) != 1 || !strings.HasPrefix(l.OS, "centos") {
		t.Fatalf("%+v %q", vg, l.OS)
	}
	var x *Block
	for i := range l.Blocks {
		if l.Blocks[i].LV == "x" && l.Blocks[i].VG == "c7vg" {
			x = &l.Blocks[i]
		}
	}
	if x == nil || x.FSType != "xfs" || x.Mounts[0] != "/mnt/x" || x.FSBytes == 0 {
		t.Fatalf("%+v", x)
	}
}

// fake builds DiskScript output from block lines (name kind sectors
// parent number start pt slaves rescan dm-name dm-uuid md-level; "-" for
// none) and extra sections.
func fake(blk []string, extra string) DiskLayout {
	var b strings.Builder
	b.WriteString("@@os\nubuntu debian\n@@blk\n")
	dev := 0
	for _, line := range blk {
		f := strings.Fields(line)
		get := func(i int) string {
			if i < len(f) && f[i] != "-" {
				return f[i]
			}
			return ""
		}
		dev++
		cols := []string{get(0), "8:" + strings.Repeat("1", dev), get(1), get(2), get(3), get(4), get(5), "0", "0", "1", get(8), get(9), get(10), get(11), "", "", get(7), get(6), ""}
		b.WriteString(strings.Join(cols, "\t") + "\n")
	}
	b.WriteString(extra + "\n@@tools\ngrowpart\nresize2fs\nxfs_growfs\npvresize\nlvextend\n@@end\n")
	l, err := ParseDisks(b.String())
	if err != nil {
		panic(err)
	}
	return l
}

func TestParseLVSegments(t *testing.T) {
	l := fake(nil, "@@pvs\n@@vgs\n  vg|100|0|4|wz--n-\n@@lvs\n  a|vg|8|-wi-a-----|linear|-1|-1\n  a|vg|8|-wi-a-----|linear|-1|-1\n  b|vg|8|-wi-a-----|linear|-1|-1\n  b|vg|8|-wi-a-----|raid1|-1|-1")
	vg := l.VG("vg")
	if len(vg.LVs) != 2 || vg.LVs[0].Segtype != "linear" || vg.LVs[1].Segtype != "raid1" {
		t.Fatalf("%+v", vg.LVs)
	}
}

func steps(p GrowPlan) (kinds, cmds []string) {
	for _, s := range p.Steps {
		kinds = append(kinds, s.Kind)
		cmds = append(cmds, s.Cmd)
	}
	return
}

func TestPlanGrowLV(t *testing.T) {
	l := layout(t, "disk-ubuntu.txt")
	p, err := PlanGrow(&l, "dm-0", 0)
	if err != nil {
		t.Fatal(err)
	}
	kinds, cmds := steps(p)
	want := []string{"growpart /dev/loop2 2", "pvresize /dev/loop2p2", "lvextend -l +100%FREE datavg/data", "resize2fs /dev/mapper/datavg-data"}
	if !slices.Equal(cmds, want) || !slices.Equal(kinds, []string{"growpart", "pvresize", "lvextend", "growfs"}) {
		t.Fatalf("%q", cmds)
	}
	// 104 MiB free now, and the PV grows by whole extents: from 700 MiB
	// plus the free space, less 1 MiB of metadata, to 868 MiB.
	if p.Max != (104+172)<<20 || p.Gain != p.Max || !p.Amount || p.What != "LV datavg/data" || p.Version != l.Version || len(p.Notes) != 0 {
		t.Fatalf("%+v", p)
	}

	// Enough room in the VG: the PV stays; rounded up to extents.
	p, err = PlanGrow(&l, "dm-0", 50<<20)
	if _, cmds := steps(p); err != nil || !slices.Equal(cmds, []string{"lvextend -L +52m datavg/data", "resize2fs /dev/mapper/datavg-data"}) || p.Gain != 52<<20 {
		t.Fatalf("%q %v", cmds, err)
	}
	// More than the VG has: the PV grows first.
	p, _ = PlanGrow(&l, "dm-0", 200<<20)
	if _, cmds := steps(p); len(cmds) != 4 || cmds[2] != "lvextend -L +200m datavg/data" {
		t.Fatalf("%q", cmds)
	}
	if _, err := PlanGrow(&l, "dm-0", 300<<20); err == nil || !strings.Contains(err.Error(), "tối đa 276 MB") {
		t.Fatal(err)
	}

	p, _ = PlanGrow(&l, "dm-1", 0)
	if _, cmds := steps(p); cmds[len(cmds)-1] != "xfs_growfs /mnt/x" {
		t.Fatalf("%q", cmds)
	}
	// Swap and an unmounted filesystem: the LV grows, a note says why
	// not the rest.
	for _, name := range []string{"dm-2", "dm-3"} {
		p, err := PlanGrow(&l, name, 0)
		kinds, _ := steps(p)
		if err != nil || kinds[len(kinds)-1] != "lvextend" || len(p.Notes) != 1 {
			t.Fatalf("%s: %v %v %q", name, err, kinds, p.Notes)
		}
	}
}

func TestPlanGrowPartAndPV(t *testing.T) {
	l := layout(t, "disk-ubuntu.txt")
	p, err := PlanGrow(&l, "loop2p2", 0)
	if _, cmds := steps(p); err != nil || !slices.Equal(cmds, []string{"growpart /dev/loop2 2", "pvresize /dev/loop2p2"}) || len(p.Notes) != 1 || p.Gain != 172<<20 {
		t.Fatalf("%q %v %+v", cmds, err, p)
	}
	// p1 has p2 right after it, and its filesystem fills it.
	_, err = PlanGrow(&l, "loop2p1", 0)
	if err == nil || !strings.Contains(err.Error(), "không còn chỗ trống") || !strings.Contains(err.Error(), `"Quét lại dung lượng" ở /dev/loop2`) {
		t.Fatal(err)
	}
	if _, err := PlanGrow(&l, "loop2", 0); err == nil || !strings.Contains(err.Error(), "có phân vùng") {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "x;reboot", "../sda", "nope"} {
		if _, err := PlanGrow(&l, bad, 0); err == nil {
			t.Fatalf("%q planned", bad)
		}
	}
	if _, err := PlanGrow(&l, "dm-0", -1); err == nil {
		t.Fatal("negative amount planned")
	}
}

func TestPlanGrowFake(t *testing.T) {
	// sda: dos, p1 ext4 on /, p2 extended, p5 logical, free at the end.
	l := fake([]string{
		"sda disk 41943040 - - - dos - scsi",
		"sda1 part 2097152 sda 1 2048",
		"sda2 part 2 sda 2 2101246",
		"sda5 part 10485760 sda 5 2101248",
		"sdb disk 20971520 - - - - - scsi",
		"vda disk 20971520",
		"dm-0 dm 20969472 - - - - sdb - cr CRYPT-LUKS2-x-cr",
		"md0 md 20969472 - - - - vda,sdb",
	}, "@@blkid\n/dev/sda1: UUID=\"u1\" TYPE=\"ext4\"\n/dev/sda5: TYPE=\"ext4\"\n/dev/vda: TYPE=\"btrfs\" UUID=\"bt\"\n@@mountinfo\n1 0 8:11 / / rw - ext4 /dev/sda1 rw\n@@df\n/dev/sda1 1032088 1 1 1% /\n@@fssize\next /dev/sda1 536870912")
	sda1 := l.Block("sda1")
	if sda1.FreeAfter != 0 || l.Block("sda").FreeEnd == 0 || l.Block("sda5").FreeAfter != 0 {
		t.Fatalf("%+v %+v", sda1, l.Block("sda"))
	}
	// The filesystem is half its partition: grow just it.
	p, err := PlanGrow(&l, "sda1", 0)
	if _, cmds := steps(p); err != nil || !slices.Equal(cmds, []string{"resize2fs /dev/sda1"}) || p.Gain != 512<<20 {
		t.Fatalf("%q %v", cmds, err)
	}
	for name, want := range map[string]string{
		"sda5": "logical", "sda2": "extended", "dm-0": "LUKS", "md0": "RAID", "sdb": "đang được dùng",
	} {
		_, err := PlanGrow(&l, name, 0)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Not mounted btrfs on a whole disk: nothing to do.
	if _, err := PlanGrow(&l, "vda", 0); err == nil {
		t.Fatal("unmounted btrfs planned")
	}
}

func TestPlanGrowMissingTool(t *testing.T) {
	l := layout(t, "disk-ubuntu.txt")
	l.Tools = slices.DeleteFunc(l.Tools, func(s string) bool { return s == "growpart" })
	// The VG has room: the plan only notes the PV cannot grow.
	p, err := PlanGrow(&l, "dm-0", 0)
	if kinds, _ := steps(p); err != nil || kinds[0] != "lvextend" || len(p.Notes) != 1 || !strings.Contains(p.Notes[0], "apt install cloud-guest-utils") {
		t.Fatalf("%v %v %q", err, kinds, p.Notes)
	}
	if _, err := PlanGrow(&l, "loop2p2", 0); err == nil || !strings.Contains(err.Error(), "cloud-guest-utils") {
		t.Fatal(err)
	}
	l.OS = "rocky rhel centos fedora"
	if _, err := PlanGrow(&l, "loop2p2", 0); err == nil || !strings.Contains(err.Error(), "dnf install cloud-utils-growpart") {
		t.Fatal(err)
	}
	l.OS = "alpine"
	l.Tools = slices.DeleteFunc(l.Tools, func(s string) bool { return s == "resize2fs" })
	if _, err := PlanGrow(&l, "dm-0", 0); err == nil || !strings.Contains(err.Error(), "apk add e2fsprogs-extra") {
		t.Fatal(err)
	}
}

func TestRescanStep(t *testing.T) {
	l := layout(t, "disk-ubuntu.txt")
	for name, want := range map[string]string{
		"loop2": "losetup -c /dev/loop2",
		"sdc":   "echo 1 > /sys/class/block/sdc/device/rescan",
		"":      "/sys/class/scsi_host/host*/scan",
	} {
		s, err := RescanStep(&l, name)
		if err != nil || !strings.Contains(s.Cmd, want) {
			t.Errorf("%q: %q %v", name, s.Cmd, err)
		}
	}
	for _, name := range []string{"loop2p1", "dm-0", "x y", "nope"} {
		if _, err := RescanStep(&l, name); err == nil {
			t.Errorf("%q rescanned", name)
		}
	}
	l.Block("sdc").Rescan = "nvme"
	if s, _ := RescanStep(&l, "sdc"); !strings.HasSuffix(s.Cmd, "/device/rescan_controller") {
		t.Fatal(s.Cmd)
	}
}

func TestShq(t *testing.T) {
	for in, want := range map[string]string{"/mnt/x": "/mnt/x", "/mnt/my data": "'/mnt/my data'", "it's": `'it'\''s'`, "": "''", "$(x)": "'$(x)'"} {
		if got := shq(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

func TestDiskScriptSyntax(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	cmd := exec.Command(sh, "-n")
	cmd.Stdin = strings.NewReader(DiskScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
