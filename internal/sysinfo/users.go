package sysinfo

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
)

// The users and SSH keys tool: local accounts, their groups, password
// state, sudo, last login and authorized_keys, and changing them. It runs
// as root on the tool shell. Password hashes never leave the server: the
// gather script prints only what kind of entry /etc/shadow holds.

// UsersScript prints the state in @@sections.
const UsersScript = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
has() { command -v "$1" >/dev/null 2>&1; }
pw() { getent passwd 2>/dev/null || cat /etc/passwd; }
echo @@me
echo "${SUDO_USER:-$(id -un)}"
echo @@passwd
pw | head -n 5000
echo @@group
{ getent group 2>/dev/null || cat /etc/group; } | head -n 5000
echo @@shadow
awk -F: '{s=$2; k="hash"; if (s=="") k="empty"; else if (s ~ /^!+$/ || s=="!*") k="bang"; else if (s ~ /^!/) k="banghash"; else if (s ~ /^[*x]/) k="star"; print $1 ":" k ":" $8}' /etc/shadow 2>/dev/null
echo @@today
echo $(( $(date +%s) / 86400 ))
echo @@sudoers
has sudo && echo "#installed"
grep -hE '^[[:space:]]*[#@]include(dir)?[[:space:]]' /etc/sudoers 2>/dev/null
for f in /etc/sudoers /etc/sudoers.d/*; do
  [ -f "$f" ] || continue
  grep -vE '^[[:space:]]*(#|$|Defaults)' "$f" 2>/dev/null | sed "s|^|$f	|"
done
echo @@lastlog
if has lastlog; then lastlog 2>/dev/null | awk 'NR>1 && !/Never logged in/'
elif has lastlog2; then lastlog2 2>/dev/null | awk 'NR>1 && !/Never logged in/'
fi
echo @@sshd
sshd -T 2>/dev/null | grep -iE '^(permitrootlogin|passwordauthentication|pubkeyauthentication|kbdinteractiveauthentication|authorizedkeysfile|allowusers|allowgroups|denyusers|denygroups|usepam|strictmodes) '
echo @@keys
pw | while IFS=: read -r u _ uid _ _ h _; do
  case $h in ""|/|/nonexistent|/dev/null) continue;; esac
  f=$h/.ssh/authorized_keys
  if [ -f "$f" ]; then
    n=0
    while IFS= read -r l || [ -n "$l" ]; do
      n=$((n+1)); [ $n -gt 500 ] && break
      printf '%s\t%s\n' "$u" "$l"
    done < "$f"
  fi
done
echo @@perm
pw | while IFS=: read -r u _ uid _ _ h _; do
  case $h in ""|/|/nonexistent|/dev/null) continue;; esac
  if [ -f "$h/.ssh/authorized_keys" ] || [ -d "$h/.ssh" ]; then
    printf '%s %s %s %s\n' "$u" "$(stat -c '%a:%U' "$h" 2>/dev/null || echo -)" "$(stat -c '%a:%U' "$h/.ssh" 2>/dev/null || echo -)" "$(stat -c '%a:%U' "$h/.ssh/authorized_keys" 2>/dev/null || echo -)"
  fi
done
echo @@shells
grep -vE '^[[:space:]]*(#|$)' /etc/shells 2>/dev/null
echo @@tools
for t in useradd usermod userdel chage gpasswd chpasswd adduser deluser addgroup delgroup visudo restorecon; do has $t && echo $t; done
b=$(command -v adduser 2>/dev/null); [ -n "$b" ] && readlink -f "$b" | grep -q busybox && echo busybox
echo @@end
`

// AuthKey is one line of authorized_keys.
type AuthKey struct {
	Type        string `json:"type,omitempty"`
	Bits        int    `json:"bits,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Comment     string `json:"comment,omitempty"`
	Options     string `json:"options,omitempty"`
	Blob        string `json:"blob,omitempty"` // base64 key: what removing matches
	Bad         string `json:"bad,omitempty"`  // a line that is no key
}

// User is a local account.
type User struct {
	Name     string    `json:"name"`
	UID      int       `json:"uid"`
	GID      int       `json:"gid"`
	Gecos    string    `json:"gecos,omitempty"`
	Home     string    `json:"home"`
	Shell    string    `json:"shell"`
	Groups   []string  `json:"groups"`   // the primary one first
	Password string    `json:"password"` // set, none (key only), empty, locked, unknown
	Expired  bool      `json:"expired"`  // the account expired: no login at all
	Sudo     string    `json:"sudo,omitempty"`
	Last     string    `json:"last,omitempty"`
	Keys     []AuthKey `json:"keys"`
	Perm     []string  `json:"perm,omitempty"` // what keeps sshd from using the keys
	System   bool      `json:"system"`
	Login    bool      `json:"login"` // the shell lets it log in
	Me       bool      `json:"me"`    // the user the app logged in as
}

// Users is what UsersScript found.
type Users struct {
	Me        string   `json:"me"`
	Users     []User   `json:"users"`
	SudoOK    bool     `json:"sudo_ok"`    // sudo is installed
	SudoGroup string   `json:"sudo_group"` // the group sudoers grants, "" none
	SudoDir   bool     `json:"sudo_dir"`   // sudoers reads /etc/sudoers.d
	SSHD      SSHD     `json:"sshd"`
	Shells    []string `json:"shells"`
	Tools     []string `json:"tools"`
	Busybox   bool     `json:"busybox"`
}

// SSHD is what sshd -T says about logging in.
type SSHD struct {
	Known       bool   `json:"known"`
	RootLogin   string `json:"root_login,omitempty"`
	Password    string `json:"password,omitempty"`
	Pubkey      string `json:"pubkey,omitempty"`
	KeysFile    string `json:"keys_file,omitempty"`
	AllowUsers  string `json:"allow_users,omitempty"`
	AllowGroups string `json:"allow_groups,omitempty"`
	DenyUsers   string `json:"deny_users,omitempty"`
	DenyGroups  string `json:"deny_groups,omitempty"`
	UsePAM      string `json:"use_pam,omitempty"`
	StrictModes string `json:"strict_modes,omitempty"`
}

// HasTool says whether the gather found command t.
func (u *Users) HasTool(t string) bool { return slices.Contains(u.Tools, t) }

// User returns the account called name.
func (u *Users) User(name string) *User {
	for i := range u.Users {
		if u.Users[i].Name == name {
			return &u.Users[i]
		}
	}
	return nil
}

// ParseUsers reads what UsersScript printed.
func ParseUsers(out string) (Users, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return Users{}, fmt.Errorf("server không trả lời đủ (%s)", lastLine(out))
	}
	us := Users{Me: first(sec["me"]), Users: []User{}, Shells: []string{}, Tools: []string{}}
	for _, t := range sec["tools"] {
		if t = strings.TrimSpace(t); t == "busybox" {
			us.Busybox = true
		} else if t != "" {
			us.Tools = append(us.Tools, t)
		}
	}
	for _, s := range sec["shells"] {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(us.Shells, s) {
			us.Shells = append(us.Shells, s)
		}
	}

	byGID := map[int]string{}
	members := map[string][]string{} // user -> supplementary groups
	groupMembers := map[string][]string{}
	for _, l := range sec["group"] {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) < 3 { // musl getent drops an empty member list
			continue
		}
		gid, err := strconv.Atoi(f[2])
		if err != nil {
			continue
		}
		if _, ok := byGID[gid]; !ok {
			byGID[gid] = f[0]
		}
		if len(f) < 4 {
			continue
		}
		for _, m := range strings.Split(f[3], ",") {
			if m = strings.TrimSpace(m); m != "" {
				members[m] = append(members[m], f[0])
				groupMembers[f[0]] = append(groupMembers[f[0]], m)
			}
		}
	}

	shadow := map[string][2]string{}
	for _, l := range sec["shadow"] {
		f := strings.Split(strings.TrimSpace(l), ":")
		if len(f) == 3 {
			shadow[f[0]] = [2]string{f[1], f[2]}
		}
	}
	today, _ := strconv.Atoi(first(sec["today"]))

	// sudoers: the groups and users it grants something.
	sudoGroups := map[string]bool{}
	sudoUsers := map[string]string{} // user -> file
	for _, l := range sec["sudoers"] {
		l = strings.TrimSpace(l)
		switch {
		case l == "#installed":
			us.SudoOK = true
			continue
		case strings.Contains(l, "include") && strings.Contains(l, "/etc/sudoers.d"):
			us.SudoDir = true
			continue
		}
		file, rule, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		f := strings.Fields(rule)
		if len(f) < 2 || strings.HasSuffix(f[0], "_Alias") || !strings.Contains(rule, "=") {
			continue
		}
		if g, ok := strings.CutPrefix(f[0], "%"); ok {
			sudoGroups[g] = true
		} else if f[0] != "root" {
			sudoUsers[f[0]] = file
		}
	}
	for _, g := range []string{"sudo", "wheel", "admin"} {
		if sudoGroups[g] && slices.Contains(groupNames(byGID), g) {
			us.SudoGroup = g
			break
		}
	}

	last := map[string]string{}
	for _, l := range sec["lastlog"] {
		f := strings.Fields(l)
		if len(f) >= 2 {
			last[f[0]] = strings.Join(f[1:], " ")
		}
	}

	for _, l := range sec["sshd"] {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		us.SSHD.Known = true
		switch strings.ToLower(k) {
		case "permitrootlogin":
			us.SSHD.RootLogin = v
		case "passwordauthentication":
			us.SSHD.Password = v
		case "pubkeyauthentication":
			us.SSHD.Pubkey = v
		case "authorizedkeysfile":
			us.SSHD.KeysFile = v
		case "allowusers":
			us.SSHD.AllowUsers = v
		case "allowgroups":
			us.SSHD.AllowGroups = v
		case "denyusers":
			us.SSHD.DenyUsers = v
		case "denygroups":
			us.SSHD.DenyGroups = v
		case "usepam":
			us.SSHD.UsePAM = v
		case "strictmodes":
			us.SSHD.StrictModes = v
		}
	}

	keys := map[string][]AuthKey{}
	for _, l := range sec["keys"] {
		u, line, ok := strings.Cut(l, "\t")
		if !ok {
			continue
		}
		if k, ok := parseAuthKey(line); ok {
			keys[u] = append(keys[u], k)
		}
	}
	perm := map[string][]string{}
	for _, l := range sec["perm"] {
		f := strings.Fields(l)
		if len(f) == 4 {
			perm[f[0]] = permProblems(f[0], f[1], f[2], f[3])
		}
	}

	for _, l := range sec["passwd"] {
		f := strings.Split(strings.TrimRight(l, "\r"), ":")
		if len(f) < 7 || f[0] == "" {
			continue
		}
		uid, err1 := strconv.Atoi(f[2])
		gid, err2 := strconv.Atoi(f[3])
		if err1 != nil || err2 != nil || us.User(f[0]) != nil {
			continue
		}
		u := User{Name: f[0], UID: uid, GID: gid, Gecos: strings.TrimRight(f[4], ","), Home: f[5], Shell: f[6], Groups: []string{}, Keys: keys[f[0]]}
		if u.Keys == nil {
			u.Keys = []AuthKey{}
		}
		if g, ok := byGID[gid]; ok {
			u.Groups = append(u.Groups, g)
		}
		for _, g := range members[u.Name] {
			if !slices.Contains(u.Groups, g) {
				u.Groups = append(u.Groups, g)
			}
		}
		u.System = uid != 0 && (uid < 1000 || uid == 65534)
		u.Login = !strings.HasSuffix(u.Shell, "/nologin") && !strings.HasSuffix(u.Shell, "/false") && u.Shell != "/bin/sync" && u.Shell != ""
		u.Me = u.Name == us.Me
		u.Password = "unknown"
		if s, ok := shadow[u.Name]; ok {
			u.Password = map[string]string{"hash": "set", "star": "none", "bang": "none", "banghash": "locked", "empty": "empty"}[s[0]]
			if exp, err := strconv.Atoi(s[1]); err == nil && today > 0 && exp <= today {
				u.Expired = true
			}
		}
		switch {
		case uid == 0:
			u.Sudo = "root"
		case sudoUsers[u.Name] != "":
			u.Sudo = "sudoers:" + sudoUsers[u.Name]
		default:
			for _, g := range u.Groups {
				if sudoGroups[g] {
					u.Sudo = "group:" + g
					break
				}
			}
		}
		u.Last = last[u.Name]
		u.Perm = perm[u.Name]
		us.Users = append(us.Users, u)
	}
	if len(us.Users) == 0 {
		return us, errors.New("không đọc được danh sách user")
	}
	return us, nil
}

func groupNames(m map[int]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// permProblems says what in a user's home makes sshd (StrictModes) skip
// its keys: modes as "755:owner".
func permProblems(user, home, dir, file string) []string {
	var p []string
	check := func(what, s string, bad uint64) {
		mode, owner, ok := strings.Cut(s, ":")
		if !ok {
			return
		}
		m, err := strconv.ParseUint(mode, 8, 32)
		if err != nil {
			return
		}
		if m&bad != 0 {
			p = append(p, fmt.Sprintf("%s có quyền %s: nhóm hoặc người khác ghi được", what, mode))
		}
		if owner != user && owner != "root" {
			p = append(p, fmt.Sprintf("%s thuộc về %s, không phải %s", what, owner, user))
		}
	}
	check("Thư mục home", home, 0o022)
	check("~/.ssh", dir, 0o022)
	check("authorized_keys", file, 0o022)
	return p
}

// parseAuthKey reads an authorized_keys line; false for blanks and
// comments.
func parseAuthKey(line string) (AuthKey, bool) {
	line = strings.TrimSpace(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return AuthKey{}, false
	}
	pk, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil || len(strings.TrimSpace(string(rest))) > 0 {
		bad := line
		if len(bad) > 80 {
			bad = bad[:77] + "..."
		}
		return AuthKey{Bad: bad}, true
	}
	k := AuthKey{Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: comment, Options: strings.Join(opts, ","),
		Blob: base64.StdEncoding.EncodeToString(pk.Marshal())}
	if c, ok := pk.(ssh.CryptoPublicKey); ok {
		if r, ok := c.CryptoPublicKey().(*rsa.PublicKey); ok {
			k.Bits = r.N.BitLen()
		}
	}
	return k, true
}

// CheckKey checks a public key someone pasted and returns it as one
// authorized_keys line, and its parsed form.
func CheckKey(s string) (string, AuthKey, error) {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r", ""))
	if strings.Contains(s, "PRIVATE KEY") {
		return "", AuthKey{}, errors.New("đây là private key: chỉ dán public key (file .pub)")
	}
	if strings.Contains(s, "\n") {
		return "", AuthKey{}, errors.New("mỗi lần thêm một key (một dòng)")
	}
	pk, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(s))
	if err != nil || len(strings.TrimSpace(string(rest))) > 0 {
		return "", AuthKey{}, errors.New("không phải public key SSH hợp lệ (dạng ssh-ed25519 AAAA... tên)")
	}
	if c, ok := pk.(ssh.CryptoPublicKey); ok {
		if r, ok := c.CryptoPublicKey().(*rsa.PublicKey); ok && r.N.BitLen() < 2048 {
			return "", AuthKey{}, fmt.Errorf("key RSA %d bit quá yếu (tối thiểu 2048)", r.N.BitLen())
		}
	}
	if strings.ContainsAny(comment, "\x00\n") {
		return "", AuthKey{}, errors.New("chú thích của key không hợp lệ")
	}
	k, _ := parseAuthKey(s)
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if len(opts) > 0 {
		line = strings.Join(opts, ",") + " " + line
	}
	if comment != "" {
		line += " " + comment
	}
	return line, k, nil
}

var (
	userNameRE = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	blobRE     = regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
)

// CheckUserName validates a new account name.
func CheckUserName(n string) error {
	if !userNameRE.MatchString(n) {
		return fmt.Errorf("tên user không hợp lệ: %q (chữ thường, số, _ và -, bắt đầu bằng chữ, tối đa 32 ký tự)", n)
	}
	return nil
}

// usHead starts every action script.
const usHead = `export LC_ALL=C
PATH=$PATH:/sbin:/usr/sbin:/usr/local/sbin
has() { command -v "$1" >/dev/null 2>&1; }
`

// shadowSet rewrites a user's /etc/shadow fields with awk, for BusyBox
// systems without usermod: field 2 by the expression p2 (of s, the old
// value) and field 8 to e. The old file stays as /etc/shadow-.
const shadowSet = `shadow_set() { # user p2-awk-expr expire
  cp -p /etc/shadow /etc/shadow- || return 1
  awk -F: -v OFS=: -v u="$1" -v e="$3" '$1==u { s=$2; ` + "$2=%s" + `; $8=e } { print }' /etc/shadow- > /etc/shadow
}
`

// target finds an account; with what set (an action), it refuses root
// and the login user, which the tool must not take away.
func (us *Users) target(name string, what string) (*User, error) {
	u := us.User(name)
	if u == nil {
		return nil, fmt.Errorf("không có user %q", name)
	}
	if u.UID == 0 && what != "" {
		return nil, fmt.Errorf("không %s root", what)
	}
	if u.Me && what != "" {
		return nil, fmt.Errorf("không %s user đang đăng nhập (%s): công cụ sẽ tự khoá mình ra ngoài", what, u.Name)
	}
	return u, nil
}

func safeHome(u *User) error {
	if !strings.HasPrefix(u.Home, "/") || u.Home == "/" || strings.ContainsAny(u.Home, "\n\x00") || strings.Contains(u.Home, "/../") {
		return fmt.Errorf("thư mục home của %s (%q) không dùng được", u.Name, u.Home)
	}
	return nil
}

// keyFileHead checks a user's ~/.ssh before root writes in it: a link
// there could point root's writes anywhere.
const keyFileHead = `g=$(id -gn "$u") || exit 1
[ -d "$h" ] || { echo "Thư mục home $h không tồn tại."; exit 1; }
if [ -L "$h/.ssh" ] || [ -L "$h/.ssh/authorized_keys" ]; then echo "~/.ssh hoặc authorized_keys là symlink: không sửa (sửa tay sau khi xem nó trỏ đi đâu)."; exit 1; fi
f=$h/.ssh/authorized_keys
`

// AddKeyScript adds a key to a user's authorized_keys.
func (us *Users) AddKeyScript(name, key string) (string, error) {
	u, err := us.target(name, "")
	if err != nil {
		return "", err
	}
	if err := safeHome(u); err != nil {
		return "", err
	}
	line, k, err := CheckKey(key)
	if err != nil {
		return "", err
	}
	for _, x := range u.Keys {
		if x.Blob == k.Blob {
			return "", fmt.Errorf("%s đã có key này (%s)", u.Name, k.Fingerprint)
		}
	}
	return usHead + "u=" + shq(u.Name) + "\nh=" + shq(u.Home) + "\nk=" + shq(line) + "\n" + keyFileHead +
		addKeyBody, nil
}

const addKeyBody = `mkdir -p "$h/.ssh" && chmod 700 "$h/.ssh" && chown "$u:$g" "$h/.ssh" || exit 1
if [ -s "$f" ] && [ -n "$(tail -c1 "$f")" ]; then echo >> "$f"; fi
printf '%s\n' "$k" >> "$f" && chmod 600 "$f" && chown "$u:$g" "$f" || exit 1
has restorecon && restorecon -R "$h/.ssh" 2>/dev/null
echo "Đã thêm key cho $u."
`

// RemoveKeyScript removes the key whose base64 blob is given from a
// user's authorized_keys. The login user keeps at least one key.
func (us *Users) RemoveKeyScript(name, blob string) (string, error) {
	u, err := us.target(name, "")
	if err != nil {
		return "", err
	}
	if err := safeHome(u); err != nil {
		return "", err
	}
	if !blobRE.MatchString(blob) {
		return "", errors.New("key không hợp lệ")
	}
	i := slices.IndexFunc(u.Keys, func(k AuthKey) bool { return k.Blob == blob })
	if i < 0 {
		return "", fmt.Errorf("%s không có key này", u.Name)
	}
	if u.Me {
		good := 0
		for _, k := range u.Keys {
			if k.Blob != "" {
				good++
			}
		}
		if good <= 1 {
			return "", fmt.Errorf("đây là key cuối cùng của user đang đăng nhập (%s): xoá đi có thể không vào lại được", u.Name)
		}
	}
	return usHead + "u=" + shq(u.Name) + "\nh=" + shq(u.Home) + "\nb=" + blob + "\n" + keyFileHead + `[ -f "$f" ] || { echo "Không có $f."; exit 1; }
cp -p "$f" "$f.bak" || exit 1
awk -v b="$b" '{ for (i = 1; i <= NF; i++) if ($i == b) next; print }' "$f.bak" > "$f" || { cat "$f.bak" > "$f"; exit 1; }
echo "Đã xoá key khỏi $f (bản cũ: $f.bak)."
`, nil
}

// NewUser is an account to create.
type NewUser struct {
	Name  string `json:"name"`
	Gecos string `json:"gecos"`
	Shell string `json:"shell"`
	Sudo  bool   `json:"sudo"`
	Key   string `json:"key"` // optional public key
}

// CreateUserScript creates an account with a home, no password (key
// login only until one is set), and optionally sudo and a key.
func (us *Users) CreateUserScript(n NewUser) (string, error) {
	if err := CheckUserName(n.Name); err != nil {
		return "", err
	}
	if us.User(n.Name) != nil {
		return "", fmt.Errorf("đã có user %s", n.Name)
	}
	if len(n.Gecos) > 100 || strings.ContainsAny(n.Gecos, ":\n\x00,") {
		return "", errors.New("tên đầy đủ không được chứa dấu : hay , và tối đa 100 ký tự")
	}
	if n.Shell == "" {
		for _, s := range []string{"/bin/bash", "/bin/sh"} {
			if slices.Contains(us.Shells, s) || len(us.Shells) == 0 {
				n.Shell = s
				break
			}
		}
	}
	if len(us.Shells) > 0 && !slices.Contains(us.Shells, n.Shell) {
		return "", fmt.Errorf("shell %q không có trong /etc/shells", n.Shell)
	}
	var line string
	if strings.TrimSpace(n.Key) != "" {
		l, _, err := CheckKey(n.Key)
		if err != nil {
			return "", err
		}
		line = l
	}
	if n.Sudo {
		if _, err := us.sudoGrant(n.Name); err != nil {
			return "", err
		}
	}
	s := usHead + fmt.Sprintf(shadowSet, `(s ~ /^!+$/ ? "*" : s)`) + "u=" + shq(n.Name) + "\nsh=" + shq(n.Shell) + "\ngecos=" + shq(n.Gecos) + "\n"
	switch {
	case us.HasTool("useradd"):
		s += `useradd -m -s "$sh" -c "$gecos" "$u" || exit 1
`
	case us.HasTool("adduser") && us.Busybox:
		s += `adduser -D -s "$sh" -g "$gecos" "$u" || exit 1
`
	default:
		return "", errors.New("server không có useradd (gói shadow / passwd)")
	}
	// No password yet: "*" lets keys in everywhere, where "!" also locks
	// out keys on sshd without PAM.
	if us.HasTool("usermod") {
		s += `case $(awk -F: -v u="$u" '$1==u {print $2}' /etc/shadow) in !|!!) usermod -p '*' "$u";; esac
`
	} else {
		s += `e=$(awk -F: -v u="$u" '$1==u {print $8}' /etc/shadow); shadow_set "$u" x "$e"
`
	}
	s += `echo "Đã tạo user $u (chưa có mật khẩu: đăng nhập bằng key, hoặc đặt mật khẩu sau)."
`
	if n.Sudo {
		g, _ := us.sudoGrant(n.Name)
		s += "(\n" + g + "\n) || exit 1\n"
	}
	if line != "" {
		s += "(\nh=$(awk -F: -v u=\"$u\" '$1==u {print $6}' /etc/passwd)\nk=" + shq(line) + "\n" + keyFileHead + addKeyBody + ") || exit 1\n"
	}
	return s, nil
}

// CheckPassword checks a new password before it goes into chpasswd.
func CheckPassword(p string) error {
	switch {
	case p == "":
		return errors.New("mật khẩu trống")
	case len(p) > 256:
		return errors.New("mật khẩu dài quá 256 ký tự")
	case strings.ContainsAny(p, "\n\r\x00"):
		return errors.New("mật khẩu không được có xuống dòng")
	}
	return nil
}

// SetPasswordScript sets a password through chpasswd's standard input
// (never a command argument, so ps does not show it), optionally to be
// changed at the next login.
func (us *Users) SetPasswordScript(name, pw string, expire bool) (string, error) {
	u, err := us.target(name, "")
	if err != nil {
		return "", err
	}
	if err := CheckPassword(pw); err != nil {
		return "", err
	}
	if !us.HasTool("chpasswd") {
		return "", errors.New("server không có chpasswd")
	}
	c := "chpasswd"
	if us.Busybox {
		c = "chpasswd -c sha512"
	}
	s := usHead + "u=" + shq(u.Name) + "\nprintf '%s\\n' " + shq(u.Name+":"+pw) + " | " + c + ` || { echo "Không đặt được mật khẩu cho $u."; exit 1; }
echo "Đã đặt mật khẩu cho $u."
`
	if expire {
		// BusyBox has neither chage nor passwd -e: a last change on day 0
		// is what they set.
		s += `if has chage; then chage -d 0 "$u"; else cp -p /etc/shadow /etc/shadow- && awk -F: -v OFS=: -v u="$u" '$1==u { $3=0 } { print }' /etc/shadow- > /etc/shadow; fi >/dev/null && echo "$u phải đổi mật khẩu khi đăng nhập lần tới."
`
	}
	return s, nil
}

// LockScript locks an account: no password and no key login (the account
// expires), running sessions stay. Never root or the login user.
func (us *Users) LockScript(name string) (string, error) {
	u, err := us.target(name, "khoá")
	if err != nil {
		return "", err
	}
	s := usHead + fmt.Sprintf(shadowSet, `(s ~ /^!/ ? s : "!" s)`) + "u=" + shq(u.Name) + "\n"
	if us.HasTool("usermod") {
		s += `usermod -L "$u" 2>/dev/null; usermod -e 1 "$u" || exit 1
`
	} else {
		s += `shadow_set "$u" x 1 || exit 1
`
	}
	return s + `echo "Đã khoá $u: không đăng nhập được bằng mật khẩu hay key nữa (phiên đang mở vẫn chạy)."
`, nil
}

// UnlockScript undoes LockScript.
func (us *Users) UnlockScript(name string) (string, error) {
	u, err := us.target(name, "")
	if err != nil {
		return "", err
	}
	s := usHead + fmt.Sprintf(shadowSet, `(s ~ /^!+$/ ? "*" : (s ~ /^!/ ? substr(s, 2) : s))`) + "u=" + shq(u.Name) + "\n"
	switch {
	case us.HasTool("chage") && us.HasTool("usermod"):
		s += `chage -E -1 "$u" || exit 1
usermod -U "$u" 2>/dev/null
case $(awk -F: -v u="$u" '$1==u {print $2}' /etc/shadow) in !|!!) usermod -p '*' "$u";; esac
`
	default:
		s += `shadow_set "$u" x "" || exit 1
`
	}
	return s + `echo "Đã mở khoá $u."
`, nil
}

// sudoGrant is the script giving name sudo: the group sudoers already
// grants, else a file in /etc/sudoers.d checked by visudo.
func (us *Users) sudoGrant(name string) (string, error) {
	if !us.SudoOK {
		return "", errors.New("server chưa cài sudo: cài gói sudo trước (apt/dnf/zypper install sudo, apk add sudo)")
	}
	s := usHead + "u=" + shq(name) + "\n"
	if g := us.SudoGroup; g != "" {
		s += "g=" + g + "\n"
		switch {
		case us.HasTool("usermod"):
			s += `usermod -aG "$g" "$u" || exit 1
`
		case us.HasTool("addgroup"):
			s += `addgroup "$u" "$g" || exit 1
`
		default:
			return "", errors.New("server không có usermod hay addgroup")
		}
		return s + `echo "Đã thêm $u vào nhóm $g (sudo)."
`, nil
	}
	if !us.SudoDir {
		return "", errors.New("sudoers không có nhóm sudo/wheel và không đọc /etc/sudoers.d: sửa sudoers bằng visudo trước")
	}
	if !us.HasTool("visudo") {
		return "", errors.New("server không có visudo để kiểm tra file sudoers")
	}
	return s + `f=/etc/sudoers.d/90-user-$u
umask 077
printf '%s ALL=(ALL:ALL) ALL\n' "$u" > "$f.tmp" && chmod 440 "$f.tmp" || exit 1
if visudo -cf "$f.tmp" >/dev/null; then mv "$f.tmp" "$f"; else rm -f "$f.tmp"; echo "visudo không nhận file sudoers mới."; exit 1; fi
echo "Đã cho $u dùng sudo ($f)."
`, nil
}

// SudoScript gives or takes sudo. Never from root or the login user.
func (us *Users) SudoScript(name string, on bool) (string, error) {
	if on {
		u, err := us.target(name, "")
		if err != nil {
			return "", err
		}
		if u.Sudo != "" {
			return "", fmt.Errorf("%s đã dùng được sudo", u.Name)
		}
		return us.sudoGrant(u.Name)
	}
	u, err := us.target(name, "bỏ sudo của")
	if err != nil {
		return "", err
	}
	s := usHead + "u=" + shq(u.Name) + "\n"
	for _, g := range u.Groups[min(1, len(u.Groups)):] {
		if g != "sudo" && g != "wheel" && g != "admin" {
			continue
		}
		switch {
		case us.HasTool("gpasswd"):
			s += "gpasswd -d \"$u\" " + g + " >/dev/null || exit 1\n"
		case us.HasTool("delgroup"):
			s += "delgroup \"$u\" " + g + " || exit 1\n"
		default:
			return "", errors.New("server không có gpasswd hay delgroup")
		}
		s += "echo \"Đã bỏ $u khỏi nhóm " + g + ".\"\n"
	}
	s += `f=/etc/sudoers.d/90-user-$u
if [ -f "$f" ]; then rm -f "$f" && echo "Đã xoá $f."; fi
`
	if f, ok := strings.CutPrefix(u.Sudo, "sudoers:"); ok && f != "/etc/sudoers.d/90-user-"+u.Name {
		s += "echo " + shq("Lưu ý: "+f+" vẫn có dòng cho "+u.Name+"; sửa bằng visudo nếu muốn bỏ hẳn.") + "\n"
	}
	return s, nil
}

// DeleteUserScript deletes an account, and its home when asked. The name
// must be typed again; never root, the login user or a system account.
func (us *Users) DeleteUserScript(name, confirm string, home bool) (string, error) {
	u, err := us.target(name, "xoá")
	if err != nil {
		return "", err
	}
	if confirm != u.Name {
		return "", errors.New("gõ lại đúng tên user để xác nhận xoá")
	}
	if u.System {
		return "", fmt.Errorf("%s là user hệ thống (uid %d): không xoá ở đây", u.Name, u.UID)
	}
	s := usHead + "u=" + shq(u.Name) + "\nh=" + shq(u.Home) + "\n"
	switch {
	case us.HasTool("userdel"):
		if home {
			s += `userdel -r "$u" || exit 1
`
		} else {
			s += `userdel "$u" || exit 1
`
		}
	case us.HasTool("deluser"):
		s += `deluser "$u" || exit 1
delgroup "$u" 2>/dev/null # its own group, when no one else uses it
`
		if home {
			s += `case $h in /home/?*) rm -rf -- "$h" && echo "Đã xoá $h.";; *) echo "Không xoá thư mục $h (không nằm trong /home).";; esac
`
		}
	default:
		return "", errors.New("server không có userdel hay deluser")
	}
	return s + `rm -f "/etc/sudoers.d/90-user-$u"
echo "Đã xoá user $u."
`, nil
}
