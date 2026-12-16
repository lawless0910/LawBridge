package desktop

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"sync"
	"testing"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sysinfo"
	"golang.org/x/crypto/ssh"
)

// usersServer answers the users tool like a root shell: the gather lists
// root, the login user admin and bob, and "eve" once created.
type usersServer struct {
	mu  sync.Mutex
	eve bool
	ran []string
	rc  string
}

func (s *usersServer) reply(script string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if script == sysinfo.UsersScript {
		pw := "root:x:0:0:root:/root:/bin/bash\nadmin:x:1000:1000::/home/admin:/bin/bash\nbob:x:1001:1001::/home/bob:/bin/bash\n"
		if s.eve {
			pw += "eve:x:1002:1002::/home/eve:/bin/bash\n"
		}
		return "@@me\nadmin\n@@passwd\n" + pw + "@@group\nsudo:x:27:admin\n@@shadow\n@@sudoers\n#installed\n/etc/sudoers\t%sudo ALL=(ALL:ALL) ALL\n@@shells\n/bin/bash\n@@tools\nuseradd\nusermod\nuserdel\nchpasswd\nchage\ngpasswd\n@@end\n"
	}
	body, ok := strings.CutSuffix(script, "\necho; echo @@rc $?")
	if !ok {
		return "?\n"
	}
	s.ran = append(s.ran, body)
	if strings.Contains(body, "useradd") && s.rc == "0" {
		s.eve = true
	}
	return "done\n\n@@rc " + s.rc + "\n"
}

func (s *usersServer) scripts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.ran...)
}

func TestUsersTool(t *testing.T) {
	us := &usersServer{rc: "0"}
	f := &fakeRootShell{reply: us.reply}
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: f.exec})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	id := st.ID

	got, err := m.UsersOpen(id)
	if err != nil || got.Me != "admin" || len(got.Users) != 3 || got.SudoGroup != "sudo" {
		t.Fatalf("%v %+v", err, got)
	}

	// Refused from the server's own state: nothing runs.
	for _, c := range []UserChange{
		{Action: "lock", User: "admin"},
		{Action: "lock", User: "root"},
		{Action: "delete", User: "bob", Confirm: "bobb"},
		{Action: "sudo", User: "admin", On: false},
		{Action: "password", User: "bob", Password: "a\nb"},
		{Action: "create", New: sysinfo.NewUser{Name: "Eve!"}},
		{Action: "chmod"},
	} {
		if _, err := m.UsersAction(id, c); err == nil {
			t.Errorf("%+v accepted", c)
		}
	}
	if n := len(us.scripts()); n != 0 {
		t.Fatalf("refused changes ran %d scripts", n)
	}

	// Create with a key, sudo and a password: two scripts, the password
	// only as chpasswd's input, and nowhere in what comes back.
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	pk, _ := ssh.NewPublicKey(pub)
	key := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))) + " eve@pc"
	const secret = "Very S3cret pw"
	r, err := m.UsersAction(id, UserChange{Action: "create", New: sysinfo.NewUser{Name: " eve ", Sudo: true, Key: key}, Password: secret, Expire: true})
	if err != nil || !r.OK || r.State.User("eve") == nil {
		t.Fatalf("create: %v %+v", err, r)
	}
	ran := us.scripts()
	if len(ran) != 2 || !strings.Contains(ran[0], "useradd") || !strings.Contains(ran[0], "usermod -aG") || !strings.Contains(ran[0], "eve@pc") {
		t.Fatalf("create scripts: %q", ran)
	}
	if !strings.Contains(ran[1], "| chpasswd") || !strings.Contains(ran[1], "eve:"+secret) || !strings.Contains(ran[1], "chage -d 0") || strings.Contains(ran[0], secret) {
		t.Errorf("password script: %s", ran[1])
	}
	if strings.Contains(r.Output, secret) {
		t.Error("the password came back in the output")
	}

	// A failing script says so.
	us.mu.Lock()
	us.rc = "1"
	us.mu.Unlock()
	r, err = m.UsersAction(id, UserChange{Action: "lock", User: "bob"})
	if err != nil || r.OK {
		t.Errorf("failed lock: %v %+v", err, r)
	}
	if last := us.scripts()[2]; !strings.Contains(last, "usermod -e 1") {
		t.Errorf("lock script: %s", last)
	}
	m.UsersClose(id)
}
