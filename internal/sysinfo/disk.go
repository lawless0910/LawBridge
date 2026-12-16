package sysinfo

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The disk tool: a server's disks, partitions, LVM and RAID, what is on
// them and where it is mounted, and how to grow them (see disk_plan.go).
// It reads /sys/class/block rather than lsblk, which BusyBox and minimal
// installs lack; blkid, df and the LVM report commands fill in the rest.
// Everything runs as root on the tool shell.

// DiskScript prints the layout in @@sections. The block lines are
// tab-separated: name, maj:min, kind, size in 512-byte sectors, parent,
// partition number, start sector, ro, removable, rotational, rescan
// method, dm name, dm uuid, md level, md state, md degraded, slaves
// (comma-separated), partition table (gpt, dos), model.
const DiskScript = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
T=; timeout 5 true 2>/dev/null && T="timeout 30"
r() { cat "$1" 2>/dev/null | head -n1; }
echo @@os
sed -n 's/^ID=//p; s/^ID_LIKE=//p' /etc/os-release 2>/dev/null | tr -d '"' | tr '\n' ' '; echo
echo @@blk
for d in /sys/class/block/*; do
  n=${d##*/}
  [ -r "$d/dev" ] || continue
  case $n in ram[0-9]*|zram[0-9]*|fd[0-9]*) continue;; esac
  s=$(r "$d/size"); [ "${s:-0}" -gt 0 ] 2>/dev/null || continue
  k=disk; p=; pn=; st=
  if [ -f "$d/partition" ]; then
    k=part; pn=$(r "$d/partition"); st=$(r "$d/start")
    p=$(readlink -f "$d"); p=${p%/*}; p=${p##*/}
  fi
  dn=; du=; ml=; ms=; mg=
  if [ -r "$d/dm/name" ]; then k=dm; dn=$(r "$d/dm/name"); du=$(r "$d/dm/uuid"); fi
  if [ -r "$d/md/level" ]; then k=md; ml=$(r "$d/md/level"); ms=$(r "$d/md/array_state"); mg=$(r "$d/md/degraded"); fi
  rs=
  case $n in
  loop*) [ $k = part ] || { k=loop; rs=loop; };;
  *) if [ -e "$d/device/rescan" ]; then rs=scsi; elif [ -e "$d/device/rescan_controller" ]; then rs=nvme; fi;;
  esac
  [ $k = part ] && rs=
  sl=$(ls "$d/slaves" 2>/dev/null | tr "\n" ,)
  pt=
  if [ $k != part ] && [ -b /dev/$n ] && ls "$d"/*/partition >/dev/null 2>&1; then
    pt=dos; for o in 1 8; do [ "$(dd if=/dev/$n bs=512 skip=$o count=1 2>/dev/null | head -c 8 | tr -d "\\000")" = "EFI PART" ] && pt=gpt; done
  fi
  mo=$(r "$d/device/model" | tr -s ' \t' '  ' | sed 's/ *$//')
  printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$n" "$(r "$d/dev")" $k "$s" "$p" "$pn" "$st" \
    "$(r "$d/ro")" "$(r "$d/removable")" "$(r "$d/queue/rotational")" "$rs" "$dn" "$du" "$ml" "$ms" "$mg" "$sl" "$pt" "$mo"
done
echo @@blkid
b=$($T blkid -c /dev/null 2>/dev/null); [ -n "$b" ] || b=$($T blkid 2>/dev/null); echo "$b"
echo @@mountinfo
cat /proc/self/mountinfo
echo @@df
$T df -P -k 2>/dev/null
echo @@fssize
awk '$3 ~ /^ext[234]$/ {print $1}' /proc/self/mounts | sort -u | while read -r d; do
  n=$(dumpe2fs -h "$d" 2>/dev/null | awk -F: '/^Block count/{c=$2} /^Block size/{s=$2} END{if (c && s) printf "%.0f", c*s}'); [ -n "$n" ] && echo "ext $d $n"
done
awk '$3 == "xfs" {print $2}' /proc/self/mounts | sort -u | while read -r m; do
  n=$(xfs_info "$m" 2>/dev/null | sed -n 's/^data *= *bsize=\([0-9]*\) *blocks=\([0-9]*\).*/\1 \2/p'); [ -n "$n" ] && echo "xfs $m $n"
done
echo @@swaps
tail -n +2 /proc/swaps 2>/dev/null | while read -r f x; do echo "$(readlink -f "$f")"; done
if command -v pvs >/dev/null 2>&1; then
  o="--noheadings --units b --nosuffix --separator |"
  echo @@pvs
  $T pvs $o -o pv_name,vg_name,pv_size,pv_free,dev_size,pe_start 2>/dev/null | while IFS='|' read -r a rest; do
    a=$(echo $a); echo "$(readlink -f "$a")|$a|$rest"; done
  echo @@vgs
  $T vgs $o -o vg_name,vg_size,vg_free,vg_extent_size,vg_attr 2>/dev/null
  echo @@lvs
  $T lvs $o -o lv_name,vg_name,lv_size,lv_attr,segtype,lv_kernel_major,lv_kernel_minor 2>/dev/null
fi
echo @@mdstat
cat /proc/mdstat 2>/dev/null
echo @@fstab
cat /etc/fstab 2>/dev/null
echo @@tools
for t in growpart resize2fs xfs_growfs btrfs pvresize lvextend losetup; do command -v $t >/dev/null 2>&1 && echo $t; done
echo @@end
`

// Block kinds.
const (
	KindDisk = "disk"
	KindPart = "part"
	KindLoop = "loop"
	KindLVM  = "lvm" // an LVM logical volume
	KindDM   = "dm"  // another device-mapper device: crypt, multipath...
	KindMD   = "md"  // software RAID
)

// Block is one block device.
type Block struct {
	Name       string   `json:"name"` // kernel name: sda1, dm-0
	Path       string   `json:"path"` // /dev/sda1, /dev/mapper/vg-root
	Kind       string   `json:"kind"`
	Size       int64    `json:"size"`
	Parent     string   `json:"parent,omitempty"` // a partition's disk
	Number     int      `json:"number,omitempty"` // a partition's number
	Start      int64    `json:"start,omitempty"`  // a partition's offset, bytes
	Slaves     []string `json:"slaves,omitempty"` // what a dm or md device sits on
	Holders    []string `json:"holders,omitempty"`
	RO         bool     `json:"ro"`
	Removable  bool     `json:"removable"`
	Rotational bool     `json:"rotational"`
	Model      string   `json:"model,omitempty"`
	Rescan     string   `json:"rescan,omitempty"` // scsi, nvme or loop: how to reread its size
	DMName     string   `json:"dm_name,omitempty"`
	DMType     string   `json:"dm_type,omitempty"` // LVM, CRYPT, mpath...
	MDLevel    string   `json:"md_level,omitempty"`
	MDState    string   `json:"md_state,omitempty"`
	MDDegraded int      `json:"md_degraded,omitempty"`
	PTType     string   `json:"pt_type,omitempty"` // gpt, dos
	FSType     string   `json:"fs_type,omitempty"`
	Label      string   `json:"label,omitempty"`
	UUID       string   `json:"uuid,omitempty"`
	Mounts     []string `json:"mounts,omitempty"`
	FSSize     int64    `json:"fs_size,omitempty"` // df, when mounted
	FSUsed     int64    `json:"fs_used,omitempty"`
	FSAvail    int64    `json:"fs_avail,omitempty"`
	FSBytes    int64    `json:"fs_bytes,omitempty"` // the filesystem's own size, when known
	Swap       bool     `json:"swap,omitempty"`
	VG         string   `json:"vg,omitempty"` // a PV's VG, or an LV's
	LV         string   `json:"lv,omitempty"` // an LV's name
	// FreeAfter is the unused space right after a partition, up to the
	// next one or the end of the disk; FreeEnd the space after a disk's
	// last partition (both 0 when too small to use).
	FreeAfter int64 `json:"free_after,omitempty"`
	FreeEnd   int64 `json:"free_end,omitempty"`
	dev       string
}

// VG is an LVM volume group.
type VG struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Free   int64  `json:"free"`
	Extent int64  `json:"extent"`
	Attr   string `json:"attr"`
	PVs    []PV   `json:"pvs"`
	LVs    []LV   `json:"lvs"`
}

// PV is an LVM physical volume.
type PV struct {
	Block   string `json:"block"` // kernel name, "" when missing
	Path    string `json:"path"`
	VG      string `json:"vg"`
	Size    int64  `json:"size"`
	Free    int64  `json:"free"`
	DevSize int64  `json:"dev_size"` // the device under it: more than Size when it can grow
	PEStart int64  `json:"pe_start"` // where its extents begin
}

// LV is an LVM logical volume.
type LV struct {
	Name    string `json:"name"`
	VG      string `json:"vg"`
	Size    int64  `json:"size"`
	Attr    string `json:"attr"`
	Segtype string `json:"segtype"`
	Block   string `json:"block"` // kernel name when active
}

// FstabEntry is one line of /etc/fstab.
type FstabEntry struct {
	Spec    string `json:"spec"`
	Mount   string `json:"mount"`
	Type    string `json:"type"`
	Options string `json:"options"`
}

// DiskLayout is what DiskScript found.
type DiskLayout struct {
	OS      string       `json:"os"` // os-release ID and ID_LIKE
	Blocks  []Block      `json:"blocks"`
	VGs     []VG         `json:"vgs"`
	LVM     bool         `json:"lvm"` // the LVM tools are installed
	MDStat  string       `json:"mdstat,omitempty"`
	Fstab   []FstabEntry `json:"fstab"`
	Tools   []string     `json:"tools"`
	Version string       `json:"version"` // changes when the layout does
}

// Block returns the block device named name.
func (l *DiskLayout) Block(name string) *Block {
	for i := range l.Blocks {
		if l.Blocks[i].Name == name {
			return &l.Blocks[i]
		}
	}
	return nil
}

// VG returns the volume group named name.
func (l *DiskLayout) VG(name string) *VG {
	for i := range l.VGs {
		if l.VGs[i].Name == name {
			return &l.VGs[i]
		}
	}
	return nil
}

// HasTool says whether the server has the command.
func (l *DiskLayout) HasTool(t string) bool { return slices.Contains(l.Tools, t) }

const (
	sector = 512
	mib    = 1 << 20
	// minFree is the least free space worth growing into: growpart
	// leaves alone anything under 1 MiB.
	minFree = 2 * mib
	// gptTail is the backup GPT at the end of a disk.
	gptTail = 33 * sector
)

// ParseDisks reads what DiskScript printed.
func ParseDisks(out string) (DiskLayout, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return DiskLayout{}, fmt.Errorf("server không trả lời đủ (%s)", lastLine(out))
	}
	l := DiskLayout{OS: first(sec["os"]), Tools: []string{}, Fstab: []FstabEntry{}, Blocks: []Block{}, VGs: []VG{}}
	for _, t := range sec["tools"] {
		if t = strings.TrimSpace(t); t != "" {
			l.Tools = append(l.Tools, t)
		}
	}
	_, l.LVM = sec["pvs"]
	byDev := map[string]*Block{}
	for _, line := range sec["blk"] {
		f := strings.Split(line, "\t")
		if len(f) < 19 {
			continue
		}
		b := Block{Name: f[0], dev: f[1], Kind: f[2], Parent: f[4], RO: f[7] == "1", Removable: f[8] == "1",
			Rotational: f[9] == "1", Rescan: f[10], DMName: f[11], MDLevel: f[13], MDState: f[14], PTType: f[17], Model: strings.TrimSpace(f[18])}
		sectors, _ := strconv.ParseInt(f[3], 10, 64)
		b.Size = sectors * sector
		b.Number, _ = strconv.Atoi(f[5])
		start, _ := strconv.ParseInt(f[6], 10, 64)
		b.Start = start * sector
		b.MDDegraded, _ = strconv.Atoi(f[15])
		for _, s := range strings.Split(f[16], ",") {
			if s != "" {
				b.Slaves = append(b.Slaves, s)
			}
		}
		b.Path = "/dev/" + b.Name
		if b.Kind == KindDM {
			b.Path = "/dev/mapper/" + b.DMName
			if t, _, ok := strings.Cut(f[12], "-"); ok {
				b.DMType = t
			}
			if b.DMType == "LVM" {
				b.Kind = KindLVM
			}
		}
		l.Blocks = append(l.Blocks, b)
	}
	slices.SortStableFunc(l.Blocks, func(a, b Block) int { return blockOrder(a, b) })
	for i := range l.Blocks {
		b := &l.Blocks[i]
		byDev[b.dev] = b
		for _, s := range b.Slaves {
			if sb := l.Block(s); sb != nil {
				sb.Holders = append(sb.Holders, b.Name)
			}
		}
	}
	for i := range l.Blocks {
		if b := &l.Blocks[i]; b.Kind == KindPart {
			if p := l.Block(b.Parent); p != nil {
				p.Holders = append(p.Holders, b.Name)
			}
		}
	}
	l.parseBlkid(sec["blkid"])
	l.parseMounts(sec["mountinfo"], sec["df"], byDev)
	l.parseFSSize(sec["fssize"])
	for _, s := range sec["swaps"] {
		if b := l.byPath(strings.TrimSpace(s)); b != nil {
			b.Swap = true
		}
	}
	l.parseLVM(sec["pvs"], sec["vgs"], sec["lvs"], byDev)
	l.freeSpace()
	l.MDStat = strings.TrimSpace(strings.Join(sec["mdstat"], "\n"))
	if !strings.Contains(l.MDStat, "md") || !strings.Contains(l.MDStat, " : ") {
		l.MDStat = ""
	}
	for _, line := range sec["fstab"] {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		e := FstabEntry{Spec: unescapeMount(f[0]), Mount: unescapeMount(f[1]), Type: f[2]}
		if len(f) > 3 {
			e.Options = f[3]
		}
		l.Fstab = append(l.Fstab, e)
	}
	h := sha256.New()
	for _, k := range []string{"blk", "pvs", "vgs", "lvs", "swaps"} {
		fmt.Fprintf(h, "@@%s\n%s\n", k, strings.Join(sec[k], "\n"))
	}
	l.Version = hex.EncodeToString(h.Sum(nil))[:16]
	return l, nil
}

var trailingDigits = regexp.MustCompile(`^(.*?)(\d+)$`)

// blockOrder sorts disks by kind then name, with numbers compared as
// numbers (sdb2 before sdb10).
func blockOrder(a, b Block) int {
	rank := map[string]int{KindDisk: 0, KindPart: 0, KindMD: 1, KindLoop: 2, KindLVM: 3, KindDM: 4}
	if r := rank[a.Kind] - rank[b.Kind]; r != 0 {
		return r
	}
	ka, kb := a.Name, b.Name
	ma, mb := trailingDigits.FindStringSubmatch(ka), trailingDigits.FindStringSubmatch(kb)
	if ma != nil && mb != nil && ma[1] == mb[1] {
		x, _ := strconv.Atoi(ma[2])
		y, _ := strconv.Atoi(mb[2])
		return x - y
	}
	return strings.Compare(ka, kb)
}

// byPath finds the block device a /dev path names: /dev/sda1,
// /dev/mapper/vg-root, /dev/dm-0.
func (l *DiskLayout) byPath(p string) *Block {
	if name, ok := strings.CutPrefix(p, "/dev/mapper/"); ok {
		for i := range l.Blocks {
			if l.Blocks[i].DMName != "" && l.Blocks[i].DMName == name {
				return &l.Blocks[i]
			}
		}
		return nil
	}
	if name, ok := strings.CutPrefix(p, "/dev/"); ok && !strings.Contains(name, "/") {
		return l.Block(name)
	}
	return nil
}

var blkidPair = regexp.MustCompile(`([A-Z_]+)="((?:[^"\\]|\\.)*)"`)

// parseBlkid reads blkid's "/dev/sda1: UUID="..." TYPE="ext4"" lines.
func (l *DiskLayout) parseBlkid(lines []string) {
	for _, line := range lines {
		p, rest, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		b := l.byPath(strings.TrimSpace(p))
		if b == nil {
			continue
		}
		for _, m := range blkidPair.FindAllStringSubmatch(rest, -1) {
			v := strings.ReplaceAll(m[2], `\"`, `"`)
			switch m[1] {
			case "TYPE":
				b.FSType = v
			case "LABEL":
				b.Label = v
			case "UUID":
				b.UUID = v
			case "PTTYPE":
				b.PTType = v
			}
		}
	}
}

// parseMounts reads /proc/self/mountinfo (which names the device by
// number) and df for the use of each mount.
func (l *DiskLayout) parseMounts(info, df []string, byDev map[string]*Block) {
	type use struct{ size, used, avail int64 }
	uses := map[string]use{}
	for _, line := range df {
		f := strings.Fields(line)
		if len(f) < 6 || f[0] == "Filesystem" {
			continue
		}
		var u use
		u.size, _ = strconv.ParseInt(f[1], 10, 64)
		u.used, _ = strconv.ParseInt(f[2], 10, 64)
		u.avail, _ = strconv.ParseInt(f[3], 10, 64)
		uses[strings.Join(f[5:], " ")] = use{u.size * 1024, u.used * 1024, u.avail * 1024}
	}
	for _, line := range info {
		pre, post, ok := strings.Cut(line, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 2 {
			continue
		}
		b := byDev[f[2]]
		if b == nil {
			b = l.byPath(g[1]) // btrfs: the number is not the disk's
		}
		if b == nil {
			continue
		}
		mp := unescapeMount(f[4])
		if f[3] != "/" || slices.Contains(b.Mounts, mp) {
			continue // a bind mount of part of it
		}
		b.Mounts = append(b.Mounts, mp)
		if b.FSType == "" {
			b.FSType = g[0]
		}
		if u, ok := uses[mp]; ok && b.FSSize == 0 {
			b.FSSize, b.FSUsed, b.FSAvail = u.size, u.used, u.avail
		}
	}
	for i := range l.Blocks {
		// Mounted once at a short path and again deep inside containers:
		// the shortest first.
		slices.SortStableFunc(l.Blocks[i].Mounts, func(a, b string) int { return len(a) - len(b) })
	}
}

// parseFSSize reads the sizes dumpe2fs and xfs_info gave: df leaves out
// the filesystem's own overhead.
func (l *DiskLayout) parseFSSize(lines []string) {
	for _, line := range lines {
		f := strings.Fields(line)
		switch {
		case len(f) == 3 && f[0] == "ext":
			if b := l.byPath(f[1]); b != nil {
				b.FSBytes, _ = strconv.ParseInt(f[2], 10, 64)
			}
		case len(f) == 4 && f[0] == "xfs":
			bs, _ := strconv.ParseInt(f[2], 10, 64)
			n, _ := strconv.ParseInt(f[3], 10, 64)
			for i := range l.Blocks {
				if slices.Contains(l.Blocks[i].Mounts, unescapeMount(f[1])) {
					l.Blocks[i].FSBytes = bs * n
				}
			}
		}
	}
}

func (l *DiskLayout) parseLVM(pvs, vgs, lvs []string, byDev map[string]*Block) {
	num := func(s string) int64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64) // some versions print 1234.00
		return int64(v)
	}
	for _, line := range vgs {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 5 {
			continue
		}
		l.VGs = append(l.VGs, VG{Name: f[0], Size: num(f[1]), Free: num(f[2]), Extent: num(f[3]), Attr: f[4], PVs: []PV{}, LVs: []LV{}})
	}
	for _, line := range pvs {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 7 {
			continue
		}
		pv := PV{Path: strings.TrimSpace(f[1]), VG: strings.TrimSpace(f[2]), Size: num(f[3]), Free: num(f[4]), DevSize: num(f[5]), PEStart: num(f[6])}
		if b := l.byPath(strings.TrimSpace(f[0])); b != nil {
			pv.Block = b.Name
			b.VG = pv.VG
		}
		if vg := l.VG(pv.VG); vg != nil {
			vg.PVs = append(vg.PVs, pv)
		}
	}
	for _, line := range lvs {
		f := strings.Split(strings.TrimSpace(line), "|")
		if len(f) < 7 {
			continue
		}
		lv := LV{Name: f[0], VG: f[1], Size: num(f[2]), Attr: f[3], Segtype: f[4]}
		if maj, min := strings.TrimSpace(f[5]), strings.TrimSpace(f[6]); maj != "" && maj != "-1" {
			if b := byDev[maj+":"+min]; b != nil {
				lv.Block = b.Name
				b.VG, b.LV = lv.VG, lv.Name
			}
		}
		vg := l.VG(lv.VG)
		if vg == nil {
			continue
		}
		// One line per segment: an LV grown before shows more than once.
		if i := slices.IndexFunc(vg.LVs, func(o LV) bool { return o.Name == lv.Name }); i >= 0 {
			if lv.Segtype != "linear" {
				vg.LVs[i].Segtype = lv.Segtype
			}
			continue
		}
		vg.LVs = append(vg.LVs, lv)
	}
}

// freeSpace works out the unused space after each partition and at the
// end of each disk.
func (l *DiskLayout) freeSpace() {
	for i := range l.Blocks {
		d := &l.Blocks[i]
		if d.Kind != KindDisk && d.Kind != KindLoop && d.Kind != KindMD {
			continue
		}
		var parts []*Block
		for j := range l.Blocks {
			if p := &l.Blocks[j]; p.Kind == KindPart && p.Parent == d.Name {
				parts = append(parts, p)
			}
		}
		if len(parts) == 0 {
			continue
		}
		slices.SortFunc(parts, func(a, b *Block) int { return cmp.Compare(a.Start, b.Start) })
		end := d.Size
		if d.PTType != "dos" {
			end -= gptTail // gpt, or not known: assume the backup is there
		}
		used := int64(0)
		for k, p := range parts {
			used = max(used, p.Start+p.Size)
			if p.Size <= 2*sector || (d.PTType == "dos" && p.Number > 4) {
				continue // an extended partition, or one inside it
			}
			next := end
			if k+1 < len(parts) {
				next = parts[k+1].Start
			}
			if free := next - (p.Start + p.Size); free >= minFree {
				p.FreeAfter = free
			}
		}
		if free := end - used; free >= minFree {
			d.FreeEnd = free
		}
	}
}
