package netcfg

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Write is one file a plan changes.
type Write struct {
	Path   string
	Data   []byte // new content; nil with Delete
	Old    []byte // content before; nil for a new file
	Mode   string // octal, for new files and netplan's root-only ones
	Delete bool
}

// Plan is a change to the server's network configuration.
type Plan struct {
	Writes   []Write
	Pre      []string // shell commands before the files change
	Verify   []string // checks after writing; on failure the old files come back, then Undo runs
	Undo     []string
	Post     []string // shell commands after; the first failing one stops the rest
	Warnings []string
}

// ErrNoChange is a plan with nothing to do.
var ErrNoChange = errors.New("không có thay đổi nào")

// Plan works out how to go from the saved configuration to want, which
// lists every interface to keep configured.
func (s *Snapshot) Plan(want []Iface) (*Plan, error) {
	for i := range want {
		normalize(&want[i])
	}
	// A card taken into a bond or bridge and left out of want keeps its
	// place, with nothing of its own.
	for _, f := range slices.Clone(want) {
		for _, m := range f.Members {
			if find(want, m) == nil {
				if h := find(s.Info.Ifaces, m); h != nil {
					want = append(want, Iface{Name: m, Kind: h.Kind})
				}
			}
		}
	}
	if err := Check(want, s.Info.Links, s.Info.Ifaces); err != nil {
		return nil, err
	}
	var p *Plan
	var err error
	// Each plan edits a fresh copy of the files: planning twice, or
	// planning and then not applying, leaves the snapshot as read.
	switch s.Info.Backend {
	case Netplan:
		var np *netplanState
		if np, err = readNetplan(s.Files, s.paths("/etc/netplan/"), s.Info.Links); err == nil {
			p, err = np.plan(s.Info.Ifaces, want)
		}
	case NM:
		p, err = nmPlan(s.conns, s.Info.Ifaces, want, s.Info.Links)
	case IfUpDown:
		var e *eniState
		if e, err = readENI(s.Files); err == nil {
			e.v2, e.query = s.eni.v2, s.eni.query
			p, err = e.plan(s.Info.Ifaces, want)
		}
	case IfCfg:
		p, err = readIfcfg(s.Files, s.Info.Links, s.icSUSE).plan(s.Info.Ifaces, want)
	case Networkd:
		p, err = readNetworkd(s.Files, s.Info.Links, s.systemdVersion()).plan(s.Info.Ifaces, want)
	default:
		return nil, errors.New("server này không có công cụ cấu hình mạng mà LawBridge hỗ trợ")
	}
	if err != nil {
		return nil, err
	}
	if len(p.Writes) == 0 && len(p.Pre) == 0 && len(p.Post) == 0 {
		return nil, ErrNoChange
	}
	if w := s.sshWarning(want); w != "" {
		p.Warnings = append([]string{w}, p.Warnings...)
	}
	return p, nil
}

// normalize drops what does not apply to the interface's kind, or to its
// bond mode.
func normalize(f *Iface) {
	trimBond(f)
	if f.Kind != VLAN {
		f.VLANLink, f.VLANID = "", 0
	}
	if f.Kind != Bridge {
		f.STP = false
	}
	if f.Kind != Bond && f.Kind != Bridge {
		f.Members = nil
	}
	clean := func(l []string) []string {
		var out []string
		for _, s := range l {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
				out = append(out, s)
			}
		}
		return out
	}
	f.Addrs, f.DNS, f.Search, f.Members = clean(f.Addrs), clean(f.DNS), clean(f.Search), clean(f.Members)
	f.Gateway4, f.Gateway6 = strings.TrimSpace(f.Gateway4), strings.TrimSpace(f.Gateway6)
	for i, a := range f.Addrs { // canonical form, so comparing works
		if p, err := netip.ParsePrefix(a); err == nil {
			f.Addrs[i] = p.String()
		}
	}
	f.Kept = nil
}

// trimBond clears the bond settings f's kind or bond mode does not use.
func trimBond(f *Iface) {
	if f.Kind != Bond {
		f.BondMode, f.BondMiimon, f.BondLACP, f.BondHash, f.BondPrimary = "", 0, "", "", ""
		f.BondUpDelay, f.BondDownDelay, f.BondMinLinks, f.BondFailMAC = 0, 0, 0, ""
		return
	}
	if f.BondMode == "" {
		return // Check says what is wrong
	}
	if !bondFits("lacp_rate", f.BondMode) {
		f.BondLACP = ""
	}
	if !bondFits("min_links", f.BondMode) {
		f.BondMinLinks = 0
	}
	if !bondFits("xmit_hash_policy", f.BondMode) {
		f.BondHash = ""
	}
	if !bondFits("primary", f.BondMode) {
		f.BondPrimary = ""
	}
	if !bondFits("fail_over_mac", f.BondMode) {
		f.BondFailMAC = ""
	}
}

// sshWarning says when the change touches the interface this SSH
// connection runs over.
func (s *Snapshot) sshWarning(want []Iface) string {
	n := s.Info.SSHIface
	if n == "" {
		return ""
	}
	old, now := find(s.Info.Ifaces, n), find(want, n)
	off := now != nil && now.Down
	if now != nil && now.Kind == VLAN {
		if p := find(want, now.VLANLink); p != nil && p.Down {
			off = true
		}
	}
	if off {
		return fmt.Sprintf("Thay đổi này tắt %s, đường của kết nối SSH (%s): kết nối sẽ mất ngay khi áp dụng và chỉ bật lại được từ console của máy.", n, s.Info.SSHAddr)
	}
	touched := false
	switch {
	case old == nil && now == nil:
	case old == nil || now == nil:
		touched = true
	default:
		touched = !sameConfig(old, now)
	}
	for _, f := range want {
		if slices.Contains(f.Members, n) {
			if o := find(s.Info.Ifaces, f.Name); o == nil || !slices.Contains(o.Members, n) {
				touched = true
			}
		}
	}
	if !touched {
		return ""
	}
	return fmt.Sprintf("Thay đổi này đụng tới %s, card đang giữ kết nối SSH (%s). Nếu cấu hình sai, kết nối sẽ mất và phải vào console của máy để sửa.", n, s.Info.SSHAddr)
}

// sameConfig compares everything the tool edits. Bond settings the mode
// does not use do not count: a saved bond that still has some is left
// alone until it is edited, and then they go.
func sameConfig(a, b *Iface) bool {
	return a.Kind == b.Kind && sameIP(a, b) && a.MTU == b.MTU && sameStrings(a.Members, b.Members) &&
		sameDevice(a, b) && a.Down == b.Down
}

// sameDevice compares what defines the device itself: what a bond, VLAN
// or bridge is created with.
func sameDevice(a, b *Iface) bool {
	x, y := *a, *b
	trimBond(&x)
	trimBond(&y)
	return x.BondMode == y.BondMode && x.BondMiimon == y.BondMiimon && x.BondLACP == y.BondLACP &&
		x.BondHash == y.BondHash && x.BondPrimary == y.BondPrimary && x.BondUpDelay == y.BondUpDelay &&
		x.BondDownDelay == y.BondDownDelay && x.BondMinLinks == y.BondMinLinks && x.BondFailMAC == y.BondFailMAC &&
		x.VLANLink == y.VLANLink && x.VLANID == y.VLANID && x.STP == y.STP
}

func sameIP(a, b *Iface) bool {
	return a.DHCP4 == b.DHCP4 && a.DHCP6 == b.DHCP6 && sameStrings(a.Addrs, b.Addrs) &&
		a.Gateway4 == b.Gateway4 && a.Gateway6 == b.Gateway6 && sameStrings(a.DNS, b.DNS) &&
		sameStrings(a.Search, b.Search) && sameRoutes(a.Routes, b.Routes)
}

// Preview shows the change for people: warnings, file diffs, commands.
func (p *Plan) Preview() string {
	var b strings.Builder
	for _, w := range p.Writes {
		switch {
		case w.Delete:
			fmt.Fprintf(&b, "Xoá file %s\n", w.Path)
			b.WriteString(Diff(string(w.Old), ""))
		case w.Old == nil:
			fmt.Fprintf(&b, "Tạo file %s\n", w.Path)
			b.WriteString(Diff("", string(w.Data)))
		default:
			fmt.Fprintf(&b, "Sửa file %s\n", w.Path)
			b.WriteString(Diff(string(w.Old), string(w.Data)))
		}
		b.WriteString("\n")
	}
	if cmds := append(append(slices.Clone(p.Pre), p.Verify...), p.Post...); len(cmds) > 0 {
		b.WriteString("Lệnh sẽ chạy (bằng root):\n")
		for _, c := range p.Pre {
			b.WriteString("  " + c + "\n")
		}
		if len(p.Writes) > 0 && len(p.Pre) > 0 {
			b.WriteString("  (ghi các file trên)\n")
		}
		for _, c := range append(slices.Clone(p.Verify), p.Post...) {
			b.WriteString("  " + c + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Result marks in the apply output.
const (
	MarkOK  = "NETCFG-OK"
	MarkErr = "NETCFG-ERR"
)

// Script is the shell that applies the plan, run as root with sh. The
// work runs in its own session (setsid), so it finishes even if the SSH
// connection drops halfway, as it may when the address changes. What it
// stages in /tmp is removed at the end; GatherScript removes what a lost
// connection left behind.
func (p *Plan) Script() string {
	var b strings.Builder
	b.WriteString("d=$(mktemp -d /tmp/netcfg.XXXXXXXX) || exit 1\n")
	for i, w := range p.Writes {
		if !w.Delete {
			fmt.Fprintf(&b, "printf %%s %s | base64 -d > \"$d/f%d\" || exit 1\n", base64.StdEncoding.EncodeToString(w.Data), i)
		}
		if w.Old != nil {
			fmt.Fprintf(&b, "printf %%s %s | base64 -d > \"$d/o%d\" || exit 1\n", base64.StdEncoding.EncodeToString(w.Old), i)
		}
	}
	fmt.Fprintf(&b, "printf %%s %s | base64 -d > \"$d/run.sh\" || exit 1\n", base64.StdEncoding.EncodeToString([]byte(p.runScript())))
	b.WriteString("setsid sh \"$d/run.sh\" \"$d\" > \"$d/out\" 2>&1 < /dev/null &\nwait $!\ncat \"$d/out\"\nrm -rf \"$d\"\n")
	return b.String()
}

// runScript does the work, from the folder Script staged the files in.
func (p *Plan) runScript() string {
	var run strings.Builder
	run.WriteString("d=$1\nfail() { echo \"" + MarkErr + " $*\"; exit 1; }\n")
	for _, c := range p.Pre {
		run.WriteString(c + "\n")
	}
	// restore puts back what the plan changed.
	run.WriteString("restore() {\n")
	for i, w := range p.Writes {
		if w.Old == nil {
			fmt.Fprintf(&run, "  rm -f %s\n", Quote(w.Path))
		} else {
			fmt.Fprintf(&run, "  cat \"$d/o%d\" > %s\n", i, Quote(w.Path))
		}
	}
	for _, c := range p.Undo {
		run.WriteString("  " + c + "\n")
	}
	run.WriteString("  :\n}\n")
	for i, w := range p.Writes {
		q := Quote(w.Path)
		if w.Delete {
			fmt.Fprintf(&run, "rm -f %s || fail %s\n", q, Quote("không xoá được "+w.Path))
			continue
		}
		fmt.Fprintf(&run, "cat \"$d/f%d\" > %s || fail %s\n", i, q, Quote("không ghi được "+w.Path))
		if w.Mode != "" {
			fmt.Fprintf(&run, "chmod %s %s\n", w.Mode, q)
		}
	}
	for _, c := range p.Verify {
		fmt.Fprintf(&run, "%s || { restore; fail %s; }\n", c, Quote("cấu hình mới không hợp lệ, đã trả lại file cũ ("+c+")"))
	}
	for _, c := range p.Post {
		fmt.Fprintf(&run, "%s || fail %s\n", c, Quote("lệnh lỗi: "+c))
	}
	run.WriteString("echo " + MarkOK + "\n")
	return run.String()
}

// Outcome reads the result of Script from its output.
func Outcome(out string) error {
	if i := strings.Index(out, MarkErr); i >= 0 {
		msg := strings.TrimSpace(out[i+len(MarkErr):])
		if before := strings.TrimSpace(out[:i]); before != "" {
			msg += "\n" + lastN(before, 6)
		}
		return errors.New(msg)
	}
	if !strings.Contains(out, MarkOK) {
		return fmt.Errorf("không rõ kết quả: %s", lastN(strings.TrimSpace(out), 6))
	}
	return nil
}

func lastN(s string, n int) string {
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = l[len(l)-n:]
	}
	return strings.Join(l, "\n")
}

// Quote quotes s for sh.
func Quote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:=,+-@") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
