package firewall

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Operations a change can make.
const (
	OpAllowPort   = "allow-port"   // open a port, optionally only to a source
	OpDenyPort    = "deny-port"    // close a port (a deny rule)
	OpAllowSource = "allow-source" // let an address in, optionally to a port
	OpDenySource  = "deny-source"  // keep an address out, optionally from a port
	OpDelete      = "delete"       // delete a rule by its ID
	OpEnable      = "enable"
	OpDisable     = "disable"
	OpPolicy      = "policy" // the incoming default
)

// Change is what the user asks for.
type Change struct {
	Op      string `json:"op"`
	Proto   string `json:"proto,omitempty"` // tcp, udp
	Ports   string `json:"ports,omitempty"` // 8080 or 8000-8100
	Source  string `json:"source,omitempty"`
	Comment string `json:"comment,omitempty"`
	Zone    string `json:"zone,omitempty"` // firewalld; "" for the default zone
	Rule    string `json:"rule,omitempty"` // OpDelete: the rule's ID
	Policy  string `json:"policy,omitempty"`
}

// Plan is a change as commands, shown before they run.
type Plan struct {
	Summary  string   `json:"summary"`
	Commands []string `json:"commands"`
	Notes    []string `json:"notes"`
	Persist  string   `json:"persist"` // how it survives a reboot, "" when it does not
	// Save writes the change where the server loads it at boot. It runs
	// once the change is kept, so a change that gets rolled back (or a
	// reboot before that) leaves the boot config as it was.
	Save []string `json:"save"`
}

// Script runs a plan's commands in order and stops at the first that
// fails. Run it as root.
func (p Plan) Script() string { return script(p.Commands) }

// SaveScript runs the commands that make a kept change survive a reboot.
func (p Plan) SaveScript() string { return script(p.Save) }

func script(cmds []string) string {
	var b strings.Builder
	b.WriteString("export LC_ALL=C\nPATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin\n")
	for _, c := range cmds {
		fmt.Fprintf(&b, "printf '%%s\\n' %s\n", q("$ "+c))
		fmt.Fprintf(&b, "%s || { rc=$?; echo \"@@failed $rc\"; exit $rc; }\n", c)
	}
	b.WriteString("echo @@done\n")
	return b.String()
}

// q quotes a word for sh.
func q(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./:,=@%+-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	portsRE   = regexp.MustCompile(`^(\d{1,5})(?:[-:](\d{1,5}))?$`)
	commentRE = regexp.MustCompile(`^[A-Za-z0-9 ._:/@#()+-]*$`)
	zoneRE    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	nameRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
)

// normalize checks a change's fields strictly and puts them in one form.
func (c *Change) normalize() error {
	c.Proto = strings.ToLower(strings.TrimSpace(c.Proto))
	c.Ports = strings.TrimSpace(c.Ports)
	c.Source = strings.TrimSpace(c.Source)
	c.Comment = strings.TrimSpace(c.Comment)
	switch c.Op {
	case OpAllowPort, OpDenyPort, OpAllowSource, OpDenySource:
	case OpDelete:
		if c.Rule == "" {
			return errors.New("chưa chọn quy tắc để xoá")
		}
		return nil
	case OpEnable, OpDisable:
		return nil
	case OpPolicy:
		if c.Policy != ActAllow && c.Policy != ActDeny && c.Policy != ActReject {
			return fmt.Errorf("chính sách %q không hợp lệ", c.Policy)
		}
		return nil
	default:
		return fmt.Errorf("thao tác %q không hợp lệ", c.Op)
	}
	if c.Ports != "" {
		m := portsRE.FindStringSubmatch(c.Ports)
		if m == nil {
			return fmt.Errorf("cổng %q không hợp lệ (ví dụ 8080 hoặc 8000-8100)", c.Ports)
		}
		lo, _ := strconv.Atoi(m[1])
		hi := lo
		if m[2] != "" {
			hi, _ = strconv.Atoi(m[2])
		}
		if lo < 1 || hi > 65535 || hi < lo {
			return fmt.Errorf("cổng %q nằm ngoài 1-65535", c.Ports)
		}
		c.Ports = strconv.Itoa(lo)
		if hi != lo {
			c.Ports += "-" + strconv.Itoa(hi)
		}
		if c.Proto == "" {
			c.Proto = "tcp"
		}
		if c.Proto != "tcp" && c.Proto != "udp" {
			return fmt.Errorf("giao thức %q không hợp lệ (tcp hoặc udp)", c.Proto)
		}
	} else {
		c.Proto = ""
	}
	if (c.Op == OpAllowPort || c.Op == OpDenyPort) && c.Ports == "" {
		return errors.New("chưa nhập cổng")
	}
	if c.Source != "" {
		if p, err := netip.ParsePrefix(c.Source); err == nil {
			p = p.Masked()
			if p.Bits() == p.Addr().BitLen() {
				c.Source = p.Addr().String()
			} else {
				c.Source = p.String()
			}
		} else if a, err := netip.ParseAddr(c.Source); err == nil && a.Zone() == "" {
			c.Source = a.Unmap().String()
		} else {
			return fmt.Errorf("địa chỉ %q không hợp lệ (IP hoặc CIDR, ví dụ 203.0.113.5 hay 10.0.0.0/8)", c.Source)
		}
	}
	if (c.Op == OpAllowSource || c.Op == OpDenySource) && c.Source == "" {
		return errors.New("chưa nhập địa chỉ nguồn")
	}
	if len(c.Comment) > 64 || !commentRE.MatchString(c.Comment) {
		return errors.New("ghi chú chỉ dùng chữ không dấu, số, khoảng trắng và . _ : / @ # ( ) + - (tối đa 64 ký tự)")
	}
	return nil
}

func (c Change) deny() bool { return c.Op == OpDenyPort || c.Op == OpDenySource }

// v6 says whether the change's source is an IPv6 one; "" for no source.
func (c Change) family() string {
	switch {
	case c.Source == "":
		return ""
	case strings.Contains(c.Source, ":"):
		return "ipv6"
	}
	return "ipv4"
}

// rule is the change as the rule it adds, for the SSH check.
func (c Change) rule() Rule {
	a := ActAllow
	if c.deny() {
		a = ActDeny
	}
	return Rule{Dir: "in", Action: a, Proto: c.Proto, Ports: c.Ports, Source: c.Source, Family: c.family()}
}

func (c Change) what() string {
	var parts []string
	if c.Ports != "" {
		parts = append(parts, "cổng "+c.Ports+"/"+c.Proto)
	}
	if c.Source != "" {
		parts = append(parts, "từ "+c.Source)
	}
	return strings.Join(parts, " ")
}

// Plan turns a change into commands, or says why it cannot be made.
func (s *State) Plan(c Change) (Plan, error) {
	if err := c.normalize(); err != nil {
		return Plan{}, err
	}
	var target *Rule
	if c.Op == OpDelete {
		for i := range s.Rules {
			if s.Rules[i].ID != "" && s.Rules[i].ID == c.Rule {
				target = &s.Rules[i]
			}
		}
		if target == nil {
			return Plan{}, errors.New("không tìm thấy quy tắc này nữa (tường lửa đã đổi?): tải lại rồi thử lại")
		}
	}
	if err := s.sshSafe(c, target); err != nil {
		return Plan{}, err
	}
	var p Plan
	var err error
	switch s.Backend {
	case BackendUFW:
		p, err = s.planUFW(c, target)
	case BackendFirewalld:
		p, err = s.planFirewalld(c, target)
	case BackendNft:
		p, err = s.planNft(c, target)
	case BackendIptables:
		p, err = s.planIptables(c, target)
	default:
		switch {
		case s.HasTool("nft"):
			p, err = s.planNft(c, target)
		case s.HasTool("iptables"):
			p, err = s.planIptables(c, target)
		default:
			err = errors.New("server không có công cụ tường lửa nào (ufw, firewalld, nftables, iptables)")
		}
	}
	if err != nil {
		return Plan{}, err
	}
	if p.Summary == "" {
		p.Summary = s.summary(c, target)
	}
	if p.Notes == nil {
		p.Notes = []string{}
	}
	if p.Save == nil {
		p.Save = []string{}
	}
	return p, nil
}

func (s *State) summary(c Change, r *Rule) string {
	switch c.Op {
	case OpAllowPort:
		return "Mở " + c.what()
	case OpDenyPort:
		return "Chặn " + c.what()
	case OpAllowSource:
		return "Cho phép " + c.what()
	case OpDenySource:
		return "Chặn " + c.what()
	case OpDelete:
		return "Xoá quy tắc: " + r.Text
	case OpEnable:
		return "Bật tường lửa (" + s.Backend + ")"
	case OpDisable:
		return "Tắt tường lửa (" + s.Backend + ")"
	case OpPolicy:
		return "Đặt chính sách mặc định cho kết nối vào: " + map[string]string{ActAllow: "cho phép", ActDeny: "chặn (drop)", ActReject: "từ chối (reject)"}[c.Policy]
	}
	return c.Op
}

// --- Keeping the SSH connection -----------------------------------------

// sshMatch says whether an incoming rule matches the SSH connection's
// packets. Rules for one interface are counted when they deny and not
// when they allow: which interface the connection uses is not known.
func (s *State) sshMatch(r Rule) bool {
	if r.Dir != "in" || r.State {
		return false
	}
	if r.Proto != "" && r.Proto != "tcp" && r.Proto != "all" {
		return false
	}
	if !portIn(r.Ports, s.SSHPort) {
		return false
	}
	if src, neg := strings.CutPrefix(r.Source, "!"); neg {
		if s.SSHClient == "" || covers(src, s.SSHClient) {
			return false
		}
	} else if r.Source != "" {
		if s.SSHClient == "" {
			// Not known: a rule for some source may or may not be ours.
			return r.Action == ActDeny || r.Action == ActReject
		}
		if !covers(r.Source, s.SSHClient) {
			return false
		}
	}
	if r.Family != "" && s.SSHClient != "" {
		if strings.Contains(s.SSHClient, ":") != (r.Family == "ipv6") {
			return false
		}
	}
	if r.Iface != "" && r.Iface != "lo" {
		return r.Action == ActDeny || r.Action == ActReject
	}
	return r.Iface != "lo"
}

// sshPasses says whether the SSH connection gets through rules taken in
// order, then the policy.
func (s *State) sshPasses(rules []Rule, policy string) bool {
	for _, r := range rules {
		if !s.sshMatch(r) {
			continue
		}
		switch r.Action {
		case ActAllow, ActLimit:
			return true
		case ActDeny, ActReject:
			return false
		}
	}
	return policy == ActAllow
}

// fwdOrder puts firewalld's rules in the order it applies them: deny rich
// rules first, then everything that allows.
func fwdOrder(rules []Rule) []Rule {
	var out []Rule
	for _, r := range rules {
		if r.Action == ActDeny || r.Action == ActReject {
			out = append(out, r)
		}
	}
	for _, r := range rules {
		if r.Action != ActDeny && r.Action != ActReject {
			out = append(out, r)
		}
	}
	return out
}

// sshAllowed says whether the SSH connection gets in with these rules and
// policy, for each place it may come in (firewalld: each zone).
func (s *State) sshAllowed(rules []Rule, policy string) bool {
	if s.Backend != BackendFirewalld {
		return s.sshPasses(rules, policy)
	}
	for _, z := range s.sshZones() {
		var zr []Rule
		for _, r := range rules {
			if r.Zone == z.Name {
				zr = append(zr, r)
			}
		}
		pol := fwdTargetPolicy(z.Target)
		if z.Default && policy != "" {
			pol = policy
		}
		if z.Target == "ACCEPT" {
			continue
		}
		if !s.sshPasses(fwdOrder(zr), pol) {
			return false
		}
	}
	return true
}

// sshZones are the firewalld zones the connection may come in by: the
// zone of a source that covers the client, else the default zone and
// those with interfaces.
func (s *State) sshZones() []Zone {
	for _, z := range s.Zones {
		for _, src := range z.Sources {
			if s.SSHClient != "" && covers(src, s.SSHClient) {
				return []Zone{z}
			}
		}
	}
	var out []Zone
	for _, z := range s.Zones {
		if z.Default || len(z.Interfaces) > 0 {
			out = append(out, z)
		}
	}
	return out
}

// sshSafe refuses a change after which the SSH connection in use would be
// blocked. Changes that turn filtering on (enable, a stricter policy) are
// planned with an allow rule for SSH first, so they pass.
func (s *State) sshSafe(c Change, target *Rule) error {
	if !s.Enabled && c.Op != OpEnable && c.Op != OpPolicy {
		return nil // nothing filters yet; enabling adds the SSH rule
	}
	before := s.sshAllowed(s.Rules, s.Policy)
	var after bool
	switch c.Op {
	case OpDenyPort, OpDenySource:
		r := c.rule()
		r.Zone = s.zoneFor(c)
		after = s.sshAllowed(append([]Rule{r}, s.Rules...), s.Policy)
	case OpDelete:
		rest := slices.DeleteFunc(slices.Clone(s.Rules), func(r Rule) bool { return r.ID == target.ID })
		after = s.sshAllowed(rest, s.Policy)
		if strings.HasPrefix(target.ID, "fwd|") && strings.Contains(target.ID, "|source|") {
			// The source leaves its zone: the client may come in by another.
			saved := s.Zones
			s.Zones = nil
			for _, z := range saved {
				z.Sources = slices.DeleteFunc(slices.Clone(z.Sources), func(x string) bool { return x == target.Source && z.Name == target.Zone })
				s.Zones = append(s.Zones, z)
			}
			after = s.sshAllowed(rest, s.Policy)
			s.Zones = saved
		}
	default:
		return nil
	}
	if before && !after {
		return fmt.Errorf("thay đổi này sẽ chặn chính kết nối SSH đang dùng (%s → cổng %d), nên không làm", orUnknown(s.SSHClient), s.SSHPort)
	}
	return nil
}

func orUnknown(ip string) string {
	if ip == "" {
		return "máy này"
	}
	return ip
}

// needSSHAllow says whether, with filtering on, the SSH connection would
// need an allow rule it does not have.
func (s *State) needSSHAllow(policy string) bool {
	return !s.sshAllowed(s.Rules, policy)
}

func (s *State) zoneFor(c Change) string {
	if c.Zone != "" {
		return c.Zone
	}
	return s.fwdDefault
}

// --- ufw ----------------------------------------------------------------

func (s *State) ufwSpec(c Change) string {
	cm := ""
	if c.Comment != "" {
		cm = " comment " + q(c.Comment)
	}
	port := strings.ReplaceAll(c.Ports, "-", ":")
	switch {
	case c.Source == "" && c.Ports != "":
		return port + "/" + c.Proto + cm
	case c.Ports == "":
		return "from " + c.Source + cm
	}
	return "from " + c.Source + " to any port " + port + " proto " + c.Proto + cm
}

func (s *State) planUFW(c Change, target *Rule) (Plan, error) {
	p := Plan{Persist: s.Persist}
	add := func(cmd string) { p.Commands = append(p.Commands, cmd) }
	sshRule := fmt.Sprintf("ufw allow %d/tcp comment 'SSH'", s.SSHPort)
	if s.ufwVersion[0] == 0 && s.ufwVersion[1] < 35 {
		sshRule = fmt.Sprintf("ufw allow %d/tcp", s.SSHPort)
	}
	prepend := s.ufwVersion[0] > 0 || s.ufwVersion[1] >= 36
	switch c.Op {
	case OpAllowPort, OpAllowSource:
		add("ufw allow " + s.ufwSpec(c))
	case OpDenyPort:
		add("ufw deny " + s.ufwSpec(c))
		p.Notes = append(p.Notes, "Quy tắc chặn được thêm vào cuối: nếu một quy tắc phía trên đang cho phép cổng này thì nó vẫn được cho qua.")
	case OpDenySource:
		if prepend {
			add("ufw prepend deny " + s.ufwSpec(c))
		} else {
			add("ufw deny " + s.ufwSpec(c))
			p.Notes = append(p.Notes, "ufw bản này không có 'prepend': quy tắc chặn nằm cuối danh sách.")
		}
	case OpDelete:
		args := strings.TrimPrefix(target.ID, "ufw|")
		add("ufw delete " + args)
	case OpEnable:
		if s.Enabled {
			return Plan{}, errors.New("ufw đã bật")
		}
		if s.needSSHAllow(s.Policy) {
			add(sshRule)
			p.Notes = append(p.Notes, fmt.Sprintf("Thêm quy tắc cho phép SSH (cổng %d) trước khi bật để không mất kết nối.", s.SSHPort))
		}
		add("ufw --force enable")
	case OpDisable:
		if !s.Enabled {
			return Plan{}, errors.New("ufw đã tắt")
		}
		add("ufw disable")
	case OpPolicy:
		if c.Policy != ActAllow && s.needSSHAllow(c.Policy) {
			add(sshRule)
			p.Notes = append(p.Notes, fmt.Sprintf("Thêm quy tắc cho phép SSH (cổng %d) trước để không mất kết nối.", s.SSHPort))
		}
		add("ufw default " + c.Policy + " incoming")
	}
	return p, nil
}

// --- firewalld ----------------------------------------------------------

func (s *State) fwdZoneOK(z string) error {
	if !zoneRE.MatchString(z) {
		return fmt.Errorf("zone %q không hợp lệ", z)
	}
	for _, x := range s.Zones {
		if x.Name == z {
			return nil
		}
	}
	return fmt.Errorf("zone %q không có hoặc không dùng", z)
}

// rich builds a rich rule.
func rich(c Change, verdict string) string {
	r := "rule"
	if f := c.family(); f != "" {
		r += ` family="` + f + `" source address="` + c.Source + `"`
	}
	if c.Ports != "" {
		r += ` port port="` + c.Ports + `" protocol="` + c.Proto + `"`
	}
	return r + " " + verdict
}

func (s *State) planFirewalld(c Change, target *Rule) (Plan, error) {
	p := Plan{Persist: s.Persist}
	zone := s.zoneFor(c)
	if c.Op != OpEnable && c.Op != OpDisable && c.Op != OpDelete {
		if err := s.fwdZoneOK(zone); err != nil {
			return Plan{}, err
		}
	}
	// Each change goes to the running firewall and to the permanent
	// config, so a reload or a reboot keeps it; while firewalld is
	// stopped, only to the permanent config.
	both := func(args string, runtime, permanent bool) {
		if s.fwdRunning {
			if runtime {
				p.Commands = append(p.Commands, "firewall-cmd "+args)
			}
			if permanent {
				p.Commands = append(p.Commands, "firewall-cmd --permanent "+args)
			}
		} else if permanent {
			p.Commands = append(p.Commands, "firewall-offline-cmd "+args)
		}
	}
	sshPort := func(z string) {
		both(fmt.Sprintf("--zone=%s --add-port=%d/tcp", z, s.SSHPort), true, true)
		p.Notes = append(p.Notes, fmt.Sprintf("Mở cổng SSH %d/tcp ở zone %s trước để không mất kết nối.", s.SSHPort, z))
	}
	switch c.Op {
	case OpAllowPort:
		if c.Source == "" {
			both("--zone="+zone+" --add-port="+c.Ports+"/"+c.Proto, true, true)
		} else {
			both("--zone="+zone+" --add-rich-rule="+q(rich(c, "accept")), true, true)
		}
	case OpAllowSource:
		both("--zone="+zone+" --add-rich-rule="+q(rich(c, "accept")), true, true)
	case OpDenyPort, OpDenySource:
		both("--zone="+zone+" --add-rich-rule="+q(rich(c, "drop")), true, true)
	case OpDelete:
		parts := strings.SplitN(target.ID, "|", 4)
		if len(parts) != 4 || !zoneRE.MatchString(parts[1]) || strings.ContainsAny(parts[3], "\n\x00") {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		z, kind, v := parts[1], parts[2], parts[3]
		flag := map[string]string{"service": "--remove-service=", "port": "--remove-port=", "rich": "--remove-rich-rule=", "source": "--remove-source="}[kind]
		if flag == "" {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		if kind == "service" && !s.fwdRunning {
			flag = "--remove-service-from-zone=" // offline-cmd: --remove-service is lokkit's
		}
		both("--zone="+z+" "+flag+q(v), target.Runtime != "permanent", target.Runtime != "runtime")
	case OpEnable:
		if s.fwdRunning {
			return Plan{}, errors.New("firewalld đã chạy")
		}
		if s.needSSHAllow(s.Policy) {
			sshPort(s.fwdDefault)
		}
		if s.init == "openrc" {
			p.Commands = append(p.Commands, "rc-update add firewalld default", "rc-service firewalld start")
		} else {
			p.Commands = append(p.Commands, "systemctl enable --now firewalld")
		}
	case OpDisable:
		if !s.fwdRunning {
			return Plan{}, errors.New("firewalld đã tắt")
		}
		if s.init == "openrc" {
			p.Commands = append(p.Commands, "rc-service firewalld stop", "rc-update del firewalld default")
		} else {
			p.Commands = append(p.Commands, "systemctl disable --now firewalld")
		}
	case OpPolicy:
		if c.Policy != ActAllow && s.needSSHAllow(c.Policy) {
			sshPort(zone)
		}
		t := map[string]string{ActAllow: "ACCEPT", ActDeny: "DROP", ActReject: "%%REJECT%%"}[c.Policy]
		if s.fwdRunning {
			p.Commands = append(p.Commands, "firewall-cmd --permanent --zone="+zone+" --set-target="+q(t), "firewall-cmd --reload")
			for _, r := range s.Rules {
				if r.Runtime == "runtime" {
					p.Notes = append(p.Notes, "Đổi target cần nạp lại firewalld: các quy tắc chỉ có trong runtime (chưa lưu permanent) sẽ mất.")
					break
				}
			}
		} else {
			p.Commands = append(p.Commands, "firewall-offline-cmd --zone="+zone+" --set-target="+q(t))
		}
	}
	return p, nil
}

// --- nftables -----------------------------------------------------------

// catchAll says whether a rule drops or rejects everything left.
func catchAll(r Rule) bool {
	return (r.Action == ActDeny || r.Action == ActReject) && r.Proto == "" && r.Ports == "" &&
		r.Source == "" && r.Iface == "" && !r.State
}

func nftExpr(c Change, verdict string) string {
	var e []string
	switch c.family() {
	case "ipv4":
		e = append(e, "ip saddr "+c.Source)
	case "ipv6":
		e = append(e, "ip6 saddr "+c.Source)
	}
	if c.Ports != "" {
		e = append(e, c.Proto+" dport "+c.Ports)
	}
	e = append(e, verdict)
	if c.Comment != "" {
		e = append(e, `comment "`+c.Comment+`"`)
	}
	return strings.Join(e, " ")
}

func (s *State) planNft(c Change, target *Rule) (Plan, error) {
	p := Plan{}
	ch := s.nftChain
	own := s.Backend != BackendNft || ch.Name == ""
	if own {
		// Nothing filters with nftables yet: the tool's own table.
		ch = nftChain{Family: "inet", Table: OwnTable, Name: "input", Policy: "accept", Base: true}
	}
	for _, n := range []string{ch.Family, ch.Table, ch.Name} {
		if !nameRE.MatchString(n) {
			return Plan{}, fmt.Errorf("tên chain %q không dùng được", n)
		}
	}
	at := ch.Family + " " + ch.Table + " " + ch.Name
	nft := func(stmt string) { p.Commands = append(p.Commands, "nft "+q(stmt)) }
	if own && c.Op != OpDisable && c.Op != OpDelete {
		nft("add table " + ch.Family + " " + ch.Table)
		nft("add chain " + at + " { type filter hook input priority 0; policy accept; }")
		p.Notes = append(p.Notes, "Tạo bảng nftables riêng "+ch.Family+" "+ch.Table+" cho các quy tắc.")
	}
	if !own && ch.Family == "ip" && c.family() == "ipv6" || !own && ch.Family == "ip6" && c.family() == "ipv4" {
		return Plan{}, fmt.Errorf("chain %s chỉ dành cho %s", at, ch.Family)
	}
	// Rules of the chain, as read, with their handles.
	type hr struct {
		Rule
		handle int
	}
	var rules []hr
	if !own {
		for _, r := range ch.Rules {
			rules = append(rules, hr{nftReadRule(r.Text), r.Handle})
		}
	}
	base := func(policy string) {
		// What a chain that drops by default needs to keep working:
		// replies, loopback, ICMP and the SSH connection.
		has := func(f func(Rule) bool) bool {
			return slices.ContainsFunc(rules, func(r hr) bool { return f(r.Rule) })
		}
		var want []string
		if !has(func(r Rule) bool { return r.State && r.Action == ActAllow }) {
			want = append(want, "ct state established,related accept")
		}
		if !has(func(r Rule) bool { return r.Iface == "lo" && r.Action == ActAllow }) {
			want = append(want, `iif "lo" accept`)
		}
		if !has(func(r Rule) bool { return strings.Contains(r.Proto, "icmp") && r.Action == ActAllow }) {
			fam := map[string]string{"ip": "icmp", "ip6": "ipv6-icmp"}[ch.Family]
			if fam == "" {
				want = append(want, "meta l4proto { icmp, ipv6-icmp } accept")
			} else {
				want = append(want, "meta l4proto "+fam+" accept")
			}
		}
		if own || s.needSSHAllow(policy) {
			want = append(want, fmt.Sprintf("tcp dport %d accept", s.SSHPort))
		}
		// Inserted at the top, last first.
		for i := len(want) - 1; i >= 0; i-- {
			nft("insert rule " + at + " " + want[i])
		}
	}
	switch c.Op {
	case OpAllowPort, OpAllowSource:
		// Before a final drop-everything rule, if the chain has one.
		pos := 0
		for _, r := range rules {
			if catchAll(r.Rule) {
				pos = r.handle
				break
			}
		}
		if pos > 0 {
			nft("insert rule " + at + " position " + strconv.Itoa(pos) + " " + nftExpr(c, "accept"))
		} else {
			nft("add rule " + at + " " + nftExpr(c, "accept"))
		}
	case OpDenyPort, OpDenySource:
		nft("insert rule " + at + " " + nftExpr(c, "drop"))
	case OpDelete:
		parts := strings.Split(target.ID, "|")
		if len(parts) != 5 || parts[0] != "nft" {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		for _, n := range parts[1:4] {
			if !nameRE.MatchString(n) {
				return Plan{}, errors.New("không xoá được quy tắc này ở đây")
			}
		}
		if _, err := strconv.Atoi(parts[4]); err != nil {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		nft("delete rule " + parts[1] + " " + parts[2] + " " + parts[3] + " handle " + parts[4])
		ch = nftChain{Family: parts[1], Table: parts[2], Name: parts[3]}
		at = ch.Family + " " + ch.Table + " " + ch.Name
	case OpEnable, OpPolicy:
		pol := c.Policy
		if c.Op == OpEnable {
			if s.Enabled {
				return Plan{}, errors.New("tường lửa đã bật")
			}
			pol = ActDeny
		}
		switch pol {
		case ActAllow:
			nft("chain " + at + " { policy accept; }")
			if rest := countDeny(s.Rules); rest > 0 {
				p.Notes = append(p.Notes, fmt.Sprintf("Còn %d quy tắc chặn vẫn có hiệu lực.", rest))
			}
		case ActDeny:
			base(pol)
			nft("chain " + at + " { policy drop; }")
		case ActReject:
			return Plan{}, errors.New("nftables: chính sách của chain chỉ có accept hoặc drop; chọn \"chặn\"")
		}
	case OpDisable:
		if !s.Enabled {
			return Plan{}, errors.New("tường lửa đã tắt")
		}
		nft("chain " + at + " { policy accept; }")
		p.Summary = "Đặt chính sách mặc định của " + at + " thành accept"
		if rest := countDeny(s.Rules); rest > 0 {
			p.Notes = append(p.Notes, fmt.Sprintf("Với nftables, \"tắt\" là cho phép mặc định: %d quy tắc chặn vẫn có hiệu lực (xoá riêng nếu cần).", rest))
		}
	}
	p.Save = s.nftPersist(ch, &p)
	return p, nil
}

func countDeny(rules []Rule) int {
	n := 0
	for _, r := range rules {
		if r.Dir == "in" && (r.Action == ActDeny || r.Action == ActReject) {
			n++
		}
	}
	return n
}

// nftPersist writes the changed table to a file nftables loads at boot:
// /etc/nftables.d/zz-<family>-<table>.nft, included from the main file.
// The file replaces the table, so a table the main file also makes ends
// up as it is now.
func (s *State) nftPersist(ch nftChain, p *Plan) []string {
	main := s.nftMain()
	if main == "" {
		p.Persist = ""
		p.Notes = append(p.Notes, "Không thấy file cấu hình nftables (/etc/nftables.conf...): thay đổi mất khi khởi động lại.")
		return nil
	}
	f := "/etc/nftables.d/zz-" + ch.Family + "-" + ch.Table + ".nft"
	tb := ch.Family + " " + ch.Table
	cmd := "mkdir -p /etc/nftables.d && { echo " + q("add table "+tb) + "; echo " + q("flush table "+tb) +
		"; nft list table " + tb + "; } > " + f + ".tmp && mv " + f + ".tmp " + f +
		" && { grep -q '^include \"/etc/nftables.d/' " + main + " || echo 'include \"/etc/nftables.d/*.nft\"' >> " + main + "; }"
	p.Persist = "Ghi bảng " + tb + " vào " + f + " (được include từ " + main + ")."
	if !s.persist.service("nftables") {
		p.Persist += " Dịch vụ nftables chưa bật nên chưa tự nạp khi khởi động."
	}
	return []string{cmd}
}

// --- iptables -----------------------------------------------------------

func iptSpec(c Change, target string) string {
	var a []string
	if c.Source != "" {
		a = append(a, "-s "+c.Source)
	}
	if c.Ports != "" {
		a = append(a, "-p "+c.Proto+" -m "+c.Proto+" --dport "+strings.ReplaceAll(c.Ports, "-", ":"))
	}
	if c.Comment != "" {
		a = append(a, "-m comment --comment "+q(c.Comment))
	}
	a = append(a, "-j "+target)
	return strings.Join(a, " ")
}

// iptTools are the commands for each IP version a change touches.
func (s *State) iptTools(fam string) []string {
	var out []string
	if fam != "ipv6" {
		out = append(out, "iptables")
	}
	if fam != "ipv4" && s.ipt6 {
		out = append(out, "ip6tables")
	}
	return out
}

func (s *State) iptInputOf(tool string) []iptRule {
	if tool == "ip6tables" {
		return s.ipt6Input
	}
	return s.iptInput
}

func (s *State) planIptables(c Change, target *Rule) (Plan, error) {
	p := Plan{}
	run := func(cmd string) { p.Commands = append(p.Commands, cmd) }
	if c.family() == "ipv6" && !s.ipt6 {
		return Plan{}, errors.New("ip6tables không dùng được trên server này")
	}
	base := func(tool string, policy string) {
		rules := s.iptInputOf(tool)
		has := func(f func(Rule) bool) bool {
			return slices.ContainsFunc(rules, func(r iptRule) bool { return f(iptReadRule(r.Args)) })
		}
		icmp := "icmp"
		if tool == "ip6tables" {
			icmp = "ipv6-icmp"
		}
		var want []string
		if !has(func(r Rule) bool { return r.State && r.Action == ActAllow }) {
			want = append(want, "-m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT")
		}
		if !has(func(r Rule) bool { return r.Iface == "lo" && r.Action == ActAllow }) {
			want = append(want, "-i lo -j ACCEPT")
		}
		if !has(func(r Rule) bool { return strings.Contains(r.Proto, "icmp") && r.Action == ActAllow }) {
			want = append(want, "-p "+icmp+" -j ACCEPT")
		}
		if s.needSSHAllow(policy) || !has(func(r Rule) bool {
			return r.Action == ActAllow && portIn(r.Ports, s.SSHPort) && r.Ports != "" && r.Source == ""
		}) {
			want = append(want, fmt.Sprintf("-p tcp -m tcp --dport %d -j ACCEPT", s.SSHPort))
		}
		for i := len(want) - 1; i >= 0; i-- {
			run(tool + " -I INPUT 1 " + want[i])
		}
	}
	for _, tool := range s.iptTools(c.family()) {
		rules := s.iptInputOf(tool)
		switch c.Op {
		case OpAllowPort, OpAllowSource:
			pos := 0
			for i, r := range rules {
				if catchAll(iptReadRule(r.Args)) {
					pos = i + 1
					break
				}
			}
			if pos > 0 {
				run(tool + " -I INPUT " + strconv.Itoa(pos) + " " + iptSpec(c, "ACCEPT"))
			} else {
				run(tool + " -A INPUT " + iptSpec(c, "ACCEPT"))
			}
		case OpDenyPort, OpDenySource:
			run(tool + " -I INPUT 1 " + iptSpec(c, "DROP"))
		case OpEnable, OpPolicy:
			pol := c.Policy
			if c.Op == OpEnable {
				if s.Enabled {
					return Plan{}, errors.New("tường lửa đã bật")
				}
				pol = ActDeny
			}
			var last *Rule
			if n := len(rules); n > 0 {
				r := iptReadRule(rules[n-1].Args)
				if catchAll(r) {
					last = &r
				}
			}
			switch pol {
			case ActAllow:
				run(tool + " -P INPUT ACCEPT")
				if last != nil {
					run(tool + " -D INPUT " + iptArgs(rules[len(rules)-1].Args))
				}
			case ActDeny:
				base(tool, pol)
				run(tool + " -P INPUT DROP")
			case ActReject:
				base(tool, pol)
				if last == nil || last.Action != ActReject {
					run(tool + " -A INPUT -j REJECT")
				}
				run(tool + " -P INPUT ACCEPT")
			}
		case OpDisable:
			if !s.Enabled {
				return Plan{}, errors.New("tường lửa đã tắt")
			}
			run(tool + " -P INPUT ACCEPT")
			p.Summary = "Đặt chính sách mặc định INPUT thành ACCEPT"
		}
	}
	if c.Op == OpDisable && countDeny(s.Rules) > 0 {
		p.Notes = append(p.Notes, fmt.Sprintf("Với iptables, \"tắt\" là cho phép mặc định: %d quy tắc chặn vẫn có hiệu lực (xoá riêng nếu cần).", countDeny(s.Rules)))
	}
	if c.Op == OpDelete {
		tool, line, ok := strings.Cut(strings.TrimPrefix(target.ID, "ipt|"), "|")
		w := iptWords(line)
		if !ok || len(w) < 3 || w[0] != "-A" || !slices.Contains([]string{"INPUT", "OUTPUT", "FORWARD"}, w[1]) {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		cmd := map[string]string{"4": "iptables", "6": "ip6tables"}[tool]
		if cmd == "" {
			return Plan{}, errors.New("không xoá được quy tắc này ở đây")
		}
		run(cmd + " -D " + w[1] + " " + iptArgs(w[2:]))
	}
	p.Save = s.iptPersist(&p)
	return p, nil
}

func iptArgs(a []string) string {
	out := make([]string, len(a))
	for i, w := range a {
		out[i] = q(w)
	}
	return strings.Join(out, " ")
}

// iptManagedRE matches the lines of other programs' chains, left out of
// the saved rules: they make them again when they start.
const iptManagedRE = `DOCKER|docker[0-9]|br-[0-9a-f]{12}|f2b-|KUBE-|cali-|cni-|FLANNEL|flannel|LIBVIRT|virbr|ts-input|ts-forward|ts-postrouting|CROWDSEC|crowdsec`

// iptPersist saves the rules to the files the distro restores at boot.
func (s *State) iptPersist(p *Plan) []string {
	v4, v6 := s.iptFiles()
	if v4 == "" {
		p.Persist = ""
		p.Notes = append(p.Notes, "Không thấy nơi lưu quy tắc iptables (iptables-persistent hay iptables-services chưa cài): thay đổi mất khi khởi động lại.")
		return nil
	}
	save := func(tool, f string) string {
		dir := f[:strings.LastIndexByte(f, '/')]
		return "mkdir -p " + dir + " && " + tool + "-save | grep -Ev " + q(iptManagedRE) + " > " + f + ".tmp && mv " + f + ".tmp " + f
	}
	out := []string{save("iptables", v4)}
	p.Persist = "Ghi quy tắc vào " + v4
	if v6 != "" && s.ipt6 {
		out = append(out, save("ip6tables", v6))
		p.Persist += " và " + v6
	}
	p.Persist += "."
	svc := map[string]string{"/etc/iptables/rules.v4": "netfilter-persistent", "/etc/sysconfig/iptables": "iptables", "/etc/iptables/rules-save": "iptables"}[v4]
	if svc != "" && !s.persist.service(svc) {
		p.Persist += " Dịch vụ " + svc + " chưa bật nên chưa tự nạp khi khởi động."
	}
	return out
}
