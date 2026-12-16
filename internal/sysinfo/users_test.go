package sysinfo

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testKey(t *testing.T, comment string) (line, blob string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pk, _ := ssh.NewPublicKey(pub)
	l := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	return l + " " + comment, strings.Fields(l)[1]
}

func usersSample(t *testing.T) (string, string, string) {
	k1, b1 := testKey(t, "me@laptop")
	k2, b2 := testKey(t, "ci")
	return `@@me
admin
@@passwd
root:x:0:0:root:/root:/bin/bash
daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin
admin:x:1000:1000:Admin,,,:/home/admin:/bin/bash
bob:x:1001:1001::/home/bob:/bin/sh
ci:x:1002:1002::/home/ci:/bin/bash
@@group
root:x:0:
sudo:x:27:admin,bob
admin:x:1000:
bob:x:1001:
ci:x:1002:
docker:x:999:ci
@@shadow
root:hash:
daemon:star:
admin:hash:
bob:bang:
ci:banghash:1
@@today
20000
@@sudoers
#installed
@includedir /etc/sudoers.d
/etc/sudoers	root	ALL=(ALL:ALL) ALL
/etc/sudoers	%sudo	ALL=(ALL:ALL) ALL
/etc/sudoers.d/ci	ci ALL=(ALL) NOPASSWD: /usr/bin/systemctl
/etc/sudoers	User_Alias ADMINS = bob
@@lastlog
admin            pts/0    10.0.0.1         Tue Dec 16 10:00:00 +0700 2025
@@sshd
permitrootlogin without-password
passwordauthentication no
pubkeyauthentication yes
usepam yes
@@keys
admin	` + k1 + `
admin	# a comment
admin	not a key at all
ci	from="10.0.0.0/8" ` + k2 + `
@@perm
admin 750:admin 700:admin 600:admin
ci 775:ci 755:ci 644:root
@@shells
/bin/sh
/bin/bash
@@tools
useradd
usermod
userdel
chage
gpasswd
chpasswd
visudo
@@end
`, b1, b2
}

func TestParseUsers(t *testing.T) {
	out, b1, b2 := usersSample(t)
	us, err := ParseUsers(out)
	if err != nil {
		t.Fatal(err)
	}
	if us.Me != "admin" || !us.SudoOK || us.SudoGroup != "sudo" || !us.SudoDir || len(us.Users) != 5 {
		t.Fatalf("%+v", us)
	}
	a := us.User("admin")
	if !a.Me || a.Password != "set" || a.Sudo != "group:sudo" || a.Gecos != "Admin" || !strings.Contains(a.Last, "10.0.0.1") {
		t.Errorf("admin: %+v", a)
	}
	if len(a.Keys) != 2 || a.Keys[0].Blob != b1 || a.Keys[0].Comment != "me@laptop" || a.Keys[0].Type != "ssh-ed25519" || a.Keys[1].Bad == "" {
		t.Errorf("admin keys: %+v", a.Keys)
	}
	if len(a.Perm) != 0 {
		t.Errorf("admin perm: %q", a.Perm)
	}
	b := us.User("bob")
	if b.Password != "none" || b.Sudo != "group:sudo" || b.Expired {
		t.Errorf("bob: %+v", b)
	}
	c := us.User("ci")
	if c.Password != "locked" || !c.Expired || c.Sudo != "sudoers:/etc/sudoers.d/ci" || c.Keys[0].Blob != b2 || c.Keys[0].Options != `from="10.0.0.0/8"` {
		t.Errorf("ci: %+v", c)
	}
	if len(c.Perm) != 1 || !strings.Contains(c.Perm[0], "home") { // a root-owned key file is fine
		t.Errorf("ci perm: %q", c.Perm)
	}
	if d := us.User("daemon"); !d.System || d.Login {
		t.Errorf("daemon: %+v", d)
	}
	if r := us.User("root"); r.Sudo != "root" || r.System {
		t.Errorf("root: %+v", r)
	}
	if us.SSHD.Password != "no" || us.SSHD.RootLogin != "without-password" {
		t.Errorf("sshd: %+v", us.SSHD)
	}
	if _, err := ParseUsers("@@me\nx\n"); err == nil {
		t.Error("cut output accepted")
	}
}

func TestCheckKey(t *testing.T) {
	k, blob := testKey(t, "me@pc")
	line, ak, err := CheckKey("  " + k + "\r\n")
	if err != nil || line != k || ak.Blob != blob {
		t.Fatalf("%q %+v %v", line, ak, err)
	}
	line, _, err = CheckKey(`no-pty,from="10.0.0.1" ` + k)
	if err != nil || !strings.HasPrefix(line, `no-pty,from="10.0.0.1" ssh-ed25519 `) {
		t.Errorf("options: %q %v", line, err)
	}
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	wk, _ := ssh.NewPublicKey(&weak.PublicKey)
	for _, bad := range []string{"", "hello", "-----BEGIN OPENSSH PRIVATE KEY-----", k + "\n" + k, string(ssh.MarshalAuthorizedKey(wk))} {
		if _, _, err := CheckKey(bad); err == nil {
			t.Errorf("%.40q accepted", bad)
		}
	}
}

func TestUserScripts(t *testing.T) {
	out, b1, b2 := usersSample(t)
	us, _ := ParseUsers(out)
	nk, _ := testKey(t, "new")

	// What must be refused.
	refused := map[string]error{}
	_, refused["lock root"] = us.LockScript("root")
	_, refused["lock me"] = us.LockScript("admin")
	_, refused["unsudo me"] = us.SudoScript("admin", false)
	_, refused["delete me"] = us.DeleteUserScript("admin", "admin", true)
	_, refused["delete root"] = us.DeleteUserScript("root", "root", true)
	_, refused["delete system"] = us.DeleteUserScript("daemon", "daemon", false)
	_, refused["delete unconfirmed"] = us.DeleteUserScript("bob", "bo", false)
	_, refused["no such user"] = us.AddKeyScript("nobody2", nk)
	_, refused["same key twice"] = us.AddKeyScript("admin", "ssh-ed25519 "+b1)
	_, refused["bad blob"] = us.RemoveKeyScript("ci", "x' ;reboot")
	_, refused["unknown key"] = us.RemoveKeyScript("ci", b1)
	_, refused["create existing"] = us.CreateUserScript(NewUser{Name: "bob"})
	_, refused["create bad name"] = us.CreateUserScript(NewUser{Name: "Bob;rm"})
	_, refused["create bad shell"] = us.CreateUserScript(NewUser{Name: "eve", Shell: "/bin/zsh"})
	_, refused["create bad gecos"] = us.CreateUserScript(NewUser{Name: "eve", Gecos: "a:b"})
	_, refused["password newline"] = us.SetPasswordScript("bob", "a\nb", false)
	_, refused["sudo again"] = us.SudoScript("bob", true)
	for what, err := range refused {
		if err == nil {
			t.Errorf("%s: accepted", what)
		}
	}
	// The login user keeps its last key.
	one := us
	one.Users = append([]User(nil), us.Users...)
	me := one.User("admin")
	me.Keys = me.Keys[:1]
	if _, err := one.RemoveKeyScript("admin", b1); err == nil || !strings.Contains(err.Error(), "cuối cùng") {
		t.Errorf("last key of the login user: %v", err)
	}

	scripts := map[string]string{}
	var err error
	if scripts["addkey"], err = us.AddKeyScript("bob", nk); err != nil {
		t.Fatal(err)
	}
	if scripts["rmkey"], err = us.RemoveKeyScript("ci", b2); err != nil {
		t.Fatal(err)
	}
	if scripts["create"], err = us.CreateUserScript(NewUser{Name: "eve", Gecos: "Eve Ops", Sudo: true, Key: nk}); err != nil {
		t.Fatal(err)
	}
	if scripts["passwd"], err = us.SetPasswordScript("bob", "S3cret 'quoted' $x", true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(scripts["passwd"], `'bob:S3cret '\''quoted'\'' $x'`) || strings.Contains(scripts["passwd"], "chpasswd 'bob") {
		t.Errorf("password not piped as quoted data:\n%s", scripts["passwd"])
	}
	if scripts["lock"], err = us.LockScript("bob"); err != nil {
		t.Fatal(err)
	}
	if scripts["unlock"], err = us.UnlockScript("ci"); err != nil {
		t.Fatal(err)
	}
	if scripts["sudo off"], err = us.SudoScript("bob", false); err != nil || !strings.Contains(scripts["sudo off"], "gpasswd -d \"$u\" sudo") {
		t.Fatalf("%v\n%s", err, scripts["sudo off"])
	}
	if scripts["sudo off ci"], err = us.SudoScript("ci", false); err != nil || !strings.Contains(scripts["sudo off ci"], "/etc/sudoers.d/ci") {
		t.Fatalf("%v\n%s", err, scripts["sudo off ci"])
	}
	if scripts["delete"], err = us.DeleteUserScript("bob", "bob", true); err != nil {
		t.Fatal(err)
	}
	// No sudo group: a checked sudoers.d file.
	nog := us
	nog.SudoGroup = ""
	if scripts["sudo file"], err = nog.SudoScript("ci", true); err == nil {
		t.Error("ci already has sudo")
	}
	if scripts["sudo file"], err = nog.SudoScript("bob", true); err == nil {
		t.Error("bob already has sudo")
	}
	nog.Users = append([]User(nil), us.Users...)
	nog.User("bob").Sudo = ""
	if scripts["sudo file"], err = nog.SudoScript("bob", true); err != nil || !strings.Contains(scripts["sudo file"], "visudo -cf") {
		t.Fatalf("%v\n%s", err, scripts["sudo file"])
	}
	bb := nog
	bb.Busybox, bb.Tools = true, []string{"adduser", "deluser", "addgroup", "delgroup", "chpasswd", "visudo"}
	if scripts["bb create"], err = bb.CreateUserScript(NewUser{Name: "eve", Shell: "/bin/sh"}); err != nil || !strings.Contains(scripts["bb create"], "adduser -D") {
		t.Fatalf("%v\n%s", err, scripts["bb create"])
	}
	if scripts["bb lock"], err = bb.LockScript("bob"); err != nil {
		t.Fatal(err)
	}
	if scripts["bb unlock"], err = bb.UnlockScript("bob"); err != nil {
		t.Fatal(err)
	}
	if scripts["bb passwd"], err = bb.SetPasswordScript("bob", "pw", false); err != nil || !strings.Contains(scripts["bb passwd"], "sha512") {
		t.Fatal(err)
	}
	if scripts["bb delete"], err = bb.DeleteUserScript("bob", "bob", true); err != nil {
		t.Fatal(err)
	}
	scripts["gather"] = UsersScript
	for name, s := range scripts {
		shSyntax(t, name, s)
	}
}

// TestUsersLive changes accounts for real (USERS_LIVE=1), as root in a
// throwaway container: GOOS=linux go test -c, then run the binary there.
// It needs a user "admin" to stand for the login user.
func TestUsersLive(t *testing.T) {
	if os.Getenv("USERS_LIVE") == "" {
		t.Skip("set USERS_LIVE=1 to change accounts on this machine")
	}
	gather := func() Users {
		t.Helper()
		out, err := exec.Command("sh", "-c", strings.Replace(UsersScript, `"${SUDO_USER:-$(id -un)}"`, "admin", 1)).CombinedOutput()
		us, perr := ParseUsers(string(out))
		if perr != nil {
			t.Fatalf("%v %v\n%s", err, perr, out)
		}
		return us
	}
	run := func(name string, s string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s refused: %v", name, err)
		}
		out, err := exec.Command("sh", "-c", s).CombinedOutput()
		t.Logf("##### %s -> %v\n%s", name, err, out)
		if err != nil {
			t.Fatalf("%s failed", name)
		}
	}
	shadow := func(u string) string {
		b, _ := os.ReadFile("/etc/shadow")
		for _, l := range strings.Split(string(b), "\n") {
			if f := strings.Split(l, ":"); f[0] == u && len(f) > 8 {
				pw := "hash"
				if !strings.HasPrefix(strings.TrimLeft(f[1], "!"), "$") {
					pw = f[1]
				} else if strings.HasPrefix(f[1], "!") {
					pw = "!hash"
				}
				return pw + ":" + f[7]
			}
		}
		return "?"
	}
	us := gather()
	t.Logf("me=%s sudo=%v group=%q dir=%v busybox=%v tools=%v sshd=%+v", us.Me, us.SudoOK, us.SudoGroup, us.SudoDir, us.Busybox, us.Tools, us.SSHD)
	k1, b1 := testKey(t, "one")
	k2, _ := testKey(t, "two")

	s, err := us.CreateUserScript(NewUser{Name: "eve", Gecos: "Eve Ops", Sudo: us.SudoOK, Key: k1})
	run("create", s, err)
	us = gather()
	e := us.User("eve")
	if e == nil || e.Gecos != "Eve Ops" || len(e.Keys) != 1 || e.Keys[0].Blob != b1 || e.Password != "none" || len(e.Perm) != 0 {
		t.Fatalf("eve: %+v", e)
	}
	if us.SudoOK && e.Sudo == "" {
		t.Errorf("eve has no sudo")
	}
	t.Logf("eve: %+v shadow %s", *e, shadow("eve"))
	if out, err := exec.Command("sh", "-c", "ls -la /home/eve/.ssh; id eve").CombinedOutput(); err == nil {
		t.Logf("%s", out)
	}

	s, err = us.AddKeyScript("eve", k2)
	run("add key", s, err)
	us = gather()
	if n := len(us.User("eve").Keys); n != 2 {
		t.Errorf("keys after add: %d", n)
	}
	s, err = us.RemoveKeyScript("eve", b1)
	run("remove key", s, err)
	us = gather()
	if k := us.User("eve").Keys; len(k) != 1 || k[0].Comment != "two" {
		t.Errorf("keys after remove: %+v", k)
	}

	s, err = us.SetPasswordScript("eve", "Tr0ub4dor&3 'x'", true)
	run("password", s, err)
	us = gather()
	if p := us.User("eve").Password; p != "set" {
		t.Errorf("password state %q", p)
	}
	t.Logf("after password: %s", shadow("eve"))

	s, err = us.LockScript("eve")
	run("lock", s, err)
	us = gather()
	if u := us.User("eve"); !u.Expired {
		t.Errorf("not locked: %+v (%s)", u, shadow("eve"))
	}
	t.Logf("locked: %s", shadow("eve"))
	s, err = us.UnlockScript("eve")
	run("unlock", s, err)
	us = gather()
	if u := us.User("eve"); u.Expired || u.Password != "set" {
		t.Errorf("not unlocked: %+v (%s)", u, shadow("eve"))
	}
	t.Logf("unlocked: %s", shadow("eve"))

	if us.SudoOK {
		s, err = us.SudoScript("eve", false)
		run("sudo off", s, err)
		us = gather()
		if u := us.User("eve"); u.Sudo != "" {
			t.Errorf("sudo still %q", u.Sudo)
		}
		s, err = us.SudoScript("eve", true)
		run("sudo on", s, err)
		us = gather()
		if u := us.User("eve"); u.Sudo == "" {
			t.Error("no sudo again")
		}
		if out, err := exec.Command("sh", "-c", "sudo -l -U eve").CombinedOutput(); true {
			t.Logf("sudo -l -U eve -> %v\n%s", err, out)
		}
	}

	s, err = us.DeleteUserScript("eve", "eve", true)
	run("delete", s, err)
	us = gather()
	if us.User("eve") != nil {
		t.Error("eve still there")
	}
	if _, err := os.Stat("/home/eve"); err == nil {
		t.Error("/home/eve still there")
	}
}
