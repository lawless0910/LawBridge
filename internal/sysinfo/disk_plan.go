package sysinfo

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Growing: the disk tool only ever makes things bigger. A plan grows a
// filesystem, a logical volume, a physical volume or a partition with
// everything under it that has room: the partition into the free space
// after it (growpart), the PV over the bigger partition (pvresize), the
// LV into the VG's free space (lvextend), then the filesystem (resize2fs,
// xfs_growfs, btrfs). Nothing is created, deleted or shrunk. The plan is
// worked out here from the layout; the commands are shown before they run.

// Step is one command of a plan.
type Step struct {
	Kind  string `json:"kind"` // growpart, pvresize, lvextend, growfs, rescan, scan
	Title string `json:"title"`
	Cmd   string `json:"cmd"`
}

// GrowPlan is what growing Target takes.
type GrowPlan struct {
	ID      string   `json:"id"`     // set by whoever keeps the plan to run it
	Target  string   `json:"target"` // block name
	What    string   `json:"what"`   // the target, for people
	Steps   []Step   `json:"steps"`
	Notes   []string `json:"notes"`
	Size    int64    `json:"size"` // the target now
	Gain    int64    `json:"gain"` // about how much it grows
	Max     int64    `json:"max"`  // an LV: the most it can grow by
	Amount  bool     `json:"amount"`
	Version string   `json:"version"` // the layout's
}

var (
	kernelNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	lvmNameRE    = regexp.MustCompile(`^[A-Za-z0-9+_.][A-Za-z0-9+_.-]{0,127}$`)
	shSafeRE     = regexp.MustCompile(`^[A-Za-z0-9/_.:+@%=,-]+$`)
)

// shq quotes s for sh, leaving plain words as they are so the commands
// read as people would type them.
func shq(s string) string {
	if s != "" && shSafeRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// CheckBlockName checks a kernel block device name before it goes into a
// command.
func CheckBlockName(name string) error {
	if !kernelNameRE.MatchString(name) {
		return fmt.Errorf("tên thiết bị không hợp lệ: %q", name)
	}
	return nil
}

// errNoRoom is wrapped by the plans that find nothing to grow into.
var errNoRoom = errors.New("không còn chỗ trống để nới")

// PlanGrow works out how to grow target (a block name) by add bytes; 0
// grows it as far as it goes. Only an LV takes an amount; the rest grow
// to fill their space.
func PlanGrow(l *DiskLayout, target string, add int64) (GrowPlan, error) {
	if err := CheckBlockName(target); err != nil {
		return GrowPlan{}, err
	}
	b := l.Block(target)
	if b == nil {
		return GrowPlan{}, fmt.Errorf("không thấy thiết bị %s trên server (đọc lại để cập nhật)", target)
	}
	if add < 0 {
		return GrowPlan{}, errors.New("dung lượng thêm không hợp lệ")
	}
	p := GrowPlan{Target: b.Name, What: b.Path, Size: b.Size, Version: l.Version, Steps: []Step{}, Notes: []string{}}
	if b.RO {
		return p, fmt.Errorf("%s chỉ đọc, không nới được", b.Path)
	}
	var err error
	switch {
	case b.Kind == KindLVM && b.LV != "":
		err = planLV(l, b, add, &p)
	case b.Kind == KindLVM:
		err = missingTool(l, "lvextend") // an LV the LVM tools did not report
	case b.VG != "":
		err = planPV(l, b, &p)
	case b.Kind == KindPart:
		err = planPart(l, b, &p)
	case b.Kind == KindDM:
		err = fmt.Errorf("%s là thiết bị %s: công cụ chưa nới loại này, cần làm tay", b.Path, dmWord(b.DMType))
	case b.Kind == KindMD:
		err = fmt.Errorf("%s là RAID phần mềm: công cụ chưa nới RAID, cần làm tay (mdadm --grow)", b.Path)
	default:
		err = planWhole(l, b, &p)
	}
	if err != nil {
		if errors.Is(err, errNoRoom) {
			return p, fmt.Errorf("%s: %w. %s", b.Path, err, rescanHint(l, b))
		}
		return p, err
	}
	return p, nil
}

func dmWord(t string) string {
	switch t {
	case "CRYPT":
		return "mã hoá (LUKS)"
	case "mpath":
		return "multipath"
	case "":
		return "device-mapper"
	}
	return t
}

// rescanHint says what to do when there is no room: the disk may have
// grown without the server knowing.
func rescanHint(l *DiskLayout, b *Block) string {
	disks := l.disksUnder(b)
	for _, d := range disks {
		if d.Rescan != "" {
			return fmt.Sprintf("Nếu vừa tăng dung lượng disk ở máy ảo, bấm \"Quét lại dung lượng\" ở %s trước.", d.Path)
		}
	}
	if len(disks) > 0 {
		return "Nếu vừa tăng dung lượng disk ở máy ảo, bấm Đọc lại; nếu dung lượng vẫn như cũ thì cần khởi động lại server."
	}
	return ""
}

// disksUnder finds the disks a device sits on.
func (l *DiskLayout) disksUnder(b *Block) []*Block {
	var out []*Block
	seen := map[string]bool{}
	var walk func(x *Block)
	walk = func(x *Block) {
		if x == nil || seen[x.Name] {
			return
		}
		seen[x.Name] = true
		switch x.Kind {
		case KindDisk, KindLoop:
			out = append(out, x)
		case KindPart:
			walk(l.Block(x.Parent))
		default:
			for _, s := range x.Slaves {
				walk(l.Block(s))
			}
		}
	}
	walk(b)
	return out
}

// growpart grows partition b into the space after it.
func (l *DiskLayout) growpartStep(b *Block) (Step, error) {
	d := l.Block(b.Parent)
	if d == nil || b.Number <= 0 {
		return Step{}, fmt.Errorf("không rõ %s là phân vùng số mấy của disk nào", b.Path)
	}
	if d.RO {
		return Step{}, fmt.Errorf("%s chỉ đọc, không nới được", d.Path)
	}
	if !l.HasTool("growpart") {
		return Step{}, missingTool(l, "growpart")
	}
	return Step{Kind: "growpart", Title: fmt.Sprintf("Nới phân vùng %s ra hết chỗ trống phía sau (thêm %s)", b.Path, Bytes(b.FreeAfter)),
		Cmd: "growpart " + shq(d.Path) + " " + fmt.Sprint(b.Number)}, nil
}

// partRoom says whether partition b can grow, and why not.
func partRoom(l *DiskLayout, b *Block) (bool, error) {
	d := l.Block(b.Parent)
	if d != nil && d.PTType == "dos" && b.Number > 4 {
		return false, fmt.Errorf("%s là phân vùng logical trong bảng MBR: công cụ không nới loại này", b.Path)
	}
	if b.Size <= 2*sector {
		return false, fmt.Errorf("%s là phân vùng extended (MBR): công cụ không nới loại này", b.Path)
	}
	return b.FreeAfter >= minFree, nil
}

// pvGrowth plans growing PV pv (on block pb) and returns how much the PV
// gains: the partition under it first, if it has room after it.
func (l *DiskLayout) pvGrowth(vg *VG, pv PV, pb *Block, p *GrowPlan) (int64, error) {
	dev := pv.DevSize
	grew := false
	if pb.Kind == KindPart {
		room, err := partRoom(l, pb)
		if err != nil {
			return 0, nil // the PV can still use what it has
		}
		if room {
			s, err := l.growpartStep(pb)
			if err != nil {
				return 0, err
			}
			p.Steps = append(p.Steps, s)
			dev += pb.FreeAfter
			grew = true
		}
	}
	ext := max(vg.Extent, 1)
	gain := (dev-pv.PEStart)/ext*ext - pv.Size
	if gain < ext && !grew {
		return 0, nil
	}
	if !l.HasTool("pvresize") {
		return 0, missingTool(l, "pvresize")
	}
	p.Steps = append(p.Steps, Step{Kind: "pvresize", Title: fmt.Sprintf("Nới PV %s cho hết thiết bị (VG %s thêm khoảng %s)", pv.Path, vg.Name, Bytes(max(gain, 0))),
		Cmd: "pvresize " + shq(pb.Path)})
	return max(gain, 0), nil
}

func planLV(l *DiskLayout, b *Block, add int64, p *GrowPlan) error {
	vg := l.VG(b.VG)
	if vg == nil {
		return fmt.Errorf("không thấy VG %s", b.VG)
	}
	var lv *LV
	for i := range vg.LVs {
		if vg.LVs[i].Name == b.LV {
			lv = &vg.LVs[i]
		}
	}
	if lv == nil {
		return fmt.Errorf("không thấy LV %s/%s", b.VG, b.LV)
	}
	if !lvmNameRE.MatchString(vg.Name) || !lvmNameRE.MatchString(lv.Name) {
		return fmt.Errorf("tên VG/LV lạ, công cụ không dùng: %s/%s", vg.Name, lv.Name)
	}
	p.What = "LV " + vg.Name + "/" + lv.Name
	if len(lv.Attr) > 0 && lv.Attr[0] != '-' || (lv.Segtype != "linear" && lv.Segtype != "striped") {
		return fmt.Errorf("LV %s/%s là loại %s (thin, snapshot, RAID...): công cụ chỉ nới LV thường, loại này cần làm tay", vg.Name, lv.Name, lv.Segtype)
	}
	if !l.HasTool("lvextend") {
		return missingTool(l, "lvextend")
	}
	ext := max(vg.Extent, 1)
	// The PVs' growth goes first in the plan but is only needed when the
	// VG's free space is not enough.
	var pvSteps GrowPlan
	pvGain := int64(0)
	for _, pv := range vg.PVs {
		pb := l.Block(pv.Block)
		if pb == nil || pb.RO {
			continue
		}
		g, err := l.pvGrowth(vg, pv, pb, &pvSteps)
		if err != nil {
			if vg.Free >= ext {
				p.Notes = append(p.Notes, err.Error()+" Kế hoạch chỉ dùng chỗ trống đang có trong VG.")
				continue
			}
			return err
		}
		pvGain += g
	}
	avail := (vg.Free + pvGain) / ext * ext
	p.Max = avail
	p.Amount = true
	if avail < ext {
		return errNoRoom
	}
	cmd := "lvextend -l +100%FREE " + vg.Name + "/" + lv.Name
	gain := avail
	if add > 0 {
		need := (add + ext - 1) / ext * ext
		if need > avail {
			return fmt.Errorf("chỉ thêm được tối đa %s", Bytes(avail))
		}
		gain = need
		cmd = fmt.Sprintf("lvextend -L +%dm %s/%s", need/mib, vg.Name, lv.Name)
		if need%mib != 0 { // extents under 1 MiB: rare, use the bytes
			cmd = fmt.Sprintf("lvextend -L +%db %s/%s", need, vg.Name, lv.Name)
		}
	}
	if add == 0 || gain > vg.Free/ext*ext {
		p.Steps = append(p.Steps, pvSteps.Steps...)
	}
	p.Steps = append(p.Steps, Step{Kind: "lvextend", Title: fmt.Sprintf("Nới LV %s/%s thêm %s", vg.Name, lv.Name, Bytes(gain)), Cmd: cmd})
	p.Gain = gain
	return fsStep(l, b, p, true)
}

func planPV(l *DiskLayout, b *Block, p *GrowPlan) error {
	vg := l.VG(b.VG)
	if vg == nil {
		return fmt.Errorf("không thấy VG %s", b.VG)
	}
	p.What = "PV " + b.Path + " (VG " + vg.Name + ")"
	var pv *PV
	for i := range vg.PVs {
		if vg.PVs[i].Block == b.Name {
			pv = &vg.PVs[i]
		}
	}
	if pv == nil {
		return fmt.Errorf("không thấy PV %s trong VG %s", b.Path, vg.Name)
	}
	if b.Kind == KindPart {
		if _, err := partRoom(l, b); err != nil {
			return err
		}
	}
	g, err := l.pvGrowth(vg, *pv, b, p)
	if err != nil {
		return err
	}
	if len(p.Steps) == 0 {
		return errNoRoom
	}
	p.Gain = g
	p.Notes = append(p.Notes, fmt.Sprintf("Chỗ mới nằm trong VG %s, chưa thuộc LV nào: chọn một LV rồi bấm Nới rộng để dùng.", vg.Name))
	return nil
}

func planPart(l *DiskLayout, b *Block, p *GrowPlan) error {
	if len(b.Holders) > 0 {
		return fmt.Errorf("%s đang được dùng bởi %s: chọn thiết bị đó để nới (hoặc server chưa cài lvm2/mdadm nên không đọc được)", b.Path, strings.Join(b.Holders, ", "))
	}
	room, err := partRoom(l, b)
	if err != nil {
		return err
	}
	if room {
		s, err := l.growpartStep(b)
		if err != nil {
			return err
		}
		p.Steps = append(p.Steps, s)
		p.Gain = b.FreeAfter
	}
	return fsStep(l, b, p, room)
}

func planWhole(l *DiskLayout, b *Block, p *GrowPlan) error {
	for _, h := range b.Holders {
		if x := l.Block(h); x != nil && x.Kind == KindPart {
			return fmt.Errorf("%s có phân vùng: chọn phân vùng cần nới", b.Path)
		}
	}
	if len(b.Holders) > 0 {
		return fmt.Errorf("%s đang được dùng bởi %s: chọn thiết bị đó để nới (hoặc server chưa cài lvm2/mdadm nên không đọc được)", b.Path, strings.Join(b.Holders, ", "))
	}
	if b.FSType == "" {
		return fmt.Errorf("%s không có filesystem nào để nới", b.Path)
	}
	return fsStep(l, b, p, false)
}

// fsStep adds growing the filesystem on b, after the device under it grew
// (grown) or alone when the filesystem looks smaller than its device.
func fsStep(l *DiskLayout, b *Block, p *GrowPlan, grown bool) error {
	mounted := len(b.Mounts) > 0
	short := mounted && fsShort(b)
	if !grown && !short {
		return errNoRoom
	}
	note := func(s string) error {
		if !grown {
			return errors.New(s)
		}
		p.Notes = append(p.Notes, s)
		return nil
	}
	switch {
	case b.Swap:
		return note("Đây là swap đang dùng: phần nới thêm chỉ thành swap sau khi swapoff, mkswap, swapon (công cụ không tự làm).")
	case b.FSType == "" || b.FSType == "LVM2_member":
		return note("Không thấy filesystem trên " + b.Path + ": chỉ nới thiết bị.")
	case b.FSType == "swap":
		return note("Đây là swap: phần nới thêm chỉ thành swap sau khi chạy lại mkswap (công cụ không tự làm).")
	}
	mp := ""
	if mounted {
		mp = b.Mounts[0]
	}
	var s Step
	switch b.FSType {
	case "ext2", "ext3", "ext4":
		if !mounted {
			return note(fmt.Sprintf("Filesystem %s trên %s chưa mount: chưa nới filesystem (khi chưa mount phải e2fsck -f trước). Mount rồi nới lại, hoặc tự chạy e2fsck -f rồi resize2fs.", b.FSType, b.Path))
		}
		if !l.HasTool("resize2fs") {
			return missingTool(l, "resize2fs")
		}
		s = Step{Kind: "growfs", Title: fmt.Sprintf("Nới filesystem %s (%s) cho hết thiết bị, không cần unmount", b.FSType, mp), Cmd: "resize2fs " + shq(b.Path)}
	case "xfs":
		if !mounted {
			return note("XFS trên " + b.Path + " chưa mount: XFS chỉ nới được khi đang mount. Mount rồi chạy xfs_growfs.")
		}
		if !l.HasTool("xfs_growfs") {
			return missingTool(l, "xfs_growfs")
		}
		s = Step{Kind: "growfs", Title: fmt.Sprintf("Nới filesystem XFS (%s) cho hết thiết bị", mp), Cmd: "xfs_growfs " + shq(mp)}
	case "btrfs":
		if !mounted {
			return note("Btrfs trên " + b.Path + " chưa mount: btrfs chỉ nới được khi đang mount.")
		}
		if !l.HasTool("btrfs") {
			return missingTool(l, "btrfs")
		}
		for i := range l.Blocks {
			if o := &l.Blocks[i]; o.Name != b.Name && o.UUID != "" && o.UUID == b.UUID {
				return note("Btrfs này trải trên nhiều thiết bị: công cụ không tự nới, cần chạy btrfs filesystem resize <devid>:max.")
			}
		}
		s = Step{Kind: "growfs", Title: fmt.Sprintf("Nới filesystem btrfs (%s) cho hết thiết bị", mp), Cmd: "btrfs filesystem resize max " + shq(mp)}
	default:
		return note(fmt.Sprintf("Filesystem %s: công cụ không tự nới loại này.", b.FSType))
	}
	p.Steps = append(p.Steps, s)
	if !grown {
		p.Notes = append(p.Notes, "Thiết bị đã lớn hơn filesystem: chỉ cần nới filesystem.")
		fs := b.FSBytes
		if fs == 0 {
			fs = b.FSSize
		}
		p.Gain = b.Size - fs
	}
	return nil
}

// fsShort says whether the filesystem on b is clearly smaller than b. With
// its own size known, by more than growing it would leave (XFS skips a
// last allocation group under 16 MiB); else by df, which leaves out the
// overhead, so only by a lot.
func fsShort(b *Block) bool {
	if b.FSBytes > 0 {
		slack := int64(minFree)
		if b.FSType == "xfs" {
			slack = 32 * mib
		}
		return b.Size-b.FSBytes > slack
	}
	return b.FSSize > 0 && b.FSSize < b.Size/10*8
}

// Packages with each tool, by distro family.
var toolPkgs = map[string]map[string]string{
	"growpart":   {"debian": "cloud-guest-utils", "rhel": "cloud-utils-growpart", "suse": "growpart", "alpine": "cloud-utils-growpart"},
	"resize2fs":  {"*": "e2fsprogs", "alpine": "e2fsprogs-extra"},
	"xfs_growfs": {"*": "xfsprogs", "alpine": "xfsprogs-extra"},
	"btrfs":      {"debian": "btrfs-progs", "rhel": "btrfs-progs", "suse": "btrfsprogs", "alpine": "btrfs-progs"},
	"pvresize":   {"*": "lvm2"},
	"lvextend":   {"*": "lvm2"},
}

// family reads os-release's ID and ID_LIKE.
func family(os string) string {
	f := " " + strings.ToLower(os) + " "
	switch {
	case strings.Contains(f, " debian ") || strings.Contains(f, " ubuntu "):
		return "debian"
	case strings.Contains(f, "suse") || strings.Contains(f, " sles "):
		return "suse"
	case strings.Contains(f, " alpine "):
		return "alpine"
	case strings.Contains(f, " rhel ") || strings.Contains(f, " fedora ") || strings.Contains(f, " centos "):
		return "rhel"
	}
	return ""
}

func missingTool(l *DiskLayout, tool string) error {
	fam := family(l.OS)
	pkg := toolPkgs[tool][fam]
	if pkg == "" {
		pkg = toolPkgs[tool]["*"]
	}
	if pkg == "" {
		return fmt.Errorf("server chưa có lệnh %s", tool)
	}
	inst := map[string]string{"debian": "apt install ", "rhel": "dnf install ", "suse": "zypper install ", "alpine": "apk add "}[fam]
	how := ""
	if inst != "" {
		how = " (" + inst + pkg + ")"
	}
	return fmt.Errorf("server chưa có lệnh %s: cài gói %s%s rồi đọc lại. Server không ra được Internet thì bật Internet cho server trước", tool, pkg, how)
}

// RescanStep rereads the size of disk name (after it grew in the
// hypervisor); name "" looks for new disks.
func RescanStep(l *DiskLayout, name string) (Step, error) {
	if name == "" {
		return Step{Kind: "scan", Title: "Tìm disk mới gắn thêm",
			Cmd: `for h in /sys/class/scsi_host/host*/scan; do [ -w "$h" ] && echo '- - -' > "$h"; done; true`}, nil
	}
	if err := CheckBlockName(name); err != nil {
		return Step{}, err
	}
	b := l.Block(name)
	if b == nil {
		return Step{}, fmt.Errorf("không thấy thiết bị %s trên server", name)
	}
	switch b.Rescan {
	case "scsi":
		return Step{Kind: "rescan", Title: "Đọc lại dung lượng " + b.Path, Cmd: "echo 1 > /sys/class/block/" + b.Name + "/device/rescan"}, nil
	case "nvme":
		return Step{Kind: "rescan", Title: "Đọc lại dung lượng " + b.Path, Cmd: "echo 1 > /sys/class/block/" + b.Name + "/device/rescan_controller"}, nil
	case "loop":
		if !l.HasTool("losetup") {
			return Step{}, errors.New("server chưa có lệnh losetup")
		}
		return Step{Kind: "rescan", Title: "Đọc lại dung lượng " + b.Path, Cmd: "losetup -c " + shq(b.Path)}, nil
	}
	return Step{}, fmt.Errorf("%s tự cập nhật dung lượng (hoặc không đọc lại được khi đang chạy): bấm Đọc lại; nếu vẫn như cũ thì cần khởi động lại server", b.Path)
}
