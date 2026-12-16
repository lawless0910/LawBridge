package uplink

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/lawless0910/LawBridge/guard"
	"github.com/lawless0910/LawBridge/internal/sshtest"
	"golang.org/x/crypto/ssh"
)

// fakeHost answers the commands Check, Install, Uninstall, GuardStatus and
// Sweep send, the way a Linux server would.
type fakeHost struct {
	sudoPassword string // "" = sudo needs none
	notSudoer    bool
	scriptOut    string // what install.sh/uninstall.sh print; "" = success
	checkOut     string // what the check script prints
	guardOut     string // what "proxy-guard status|sweep" prints
	guardRC      uint32
	guardStderr  string

	mu        sync.Mutex
	files     map[string][]byte
	removed   []string
	passwords []string
	ran       []string
}

const stage = "/tmp/proxy.AbCd1234"

func (h *fakeHost) exec(e *sshtest.Exec) uint32 {
	e.Command = unwrapElevate(e.Command)
	h.mu.Lock()
	h.ran = append(h.ran, e.Command)
	h.mu.Unlock()
	switch {
	case e.Command == "mktemp -d /tmp/proxy.XXXXXXXX":
		fmt.Fprintln(e.Stdout, stage)
		return 0
	case strings.HasPrefix(e.Command, "cat > "+stage+"/"):
		b, _ := io.ReadAll(e.Stdin)
		h.mu.Lock()
		if h.files == nil {
			h.files = map[string][]byte{}
		}
		h.files[strings.TrimPrefix(e.Command, "cat > ")] = b
		h.mu.Unlock()
		return 0
	case e.Command == "rm -rf "+stage:
		h.mu.Lock()
		h.removed = append(h.removed, stage)
		h.mu.Unlock()
		return 0
	case e.Command == "sh -s":
		script, _ := io.ReadAll(e.Stdin)
		if string(script) != checkScript {
			return 2
		}
		io.WriteString(e.Stdout, h.checkOut)
		return 0
	case strings.HasPrefix(e.Command, "sudo -p "+SudoPrompt+" "):
		return h.sudo(e, strings.TrimPrefix(e.Command, "sudo -p "+SudoPrompt+" "))
	case strings.HasPrefix(e.Command, "sudo -n "+guard.Path+" "):
		io.WriteString(e.Stdout, h.guardOut)
		io.WriteString(e.Stderr, h.guardStderr)
		return h.guardRC
	}
	fmt.Fprintf(e.Stderr, "unexpected command %q\n", e.Command)
	return 127
}

func (h *fakeHost) sudo(e *sshtest.Exec, cmd string) uint32 {
	if !e.PTY {
		io.WriteString(e.Stdout, "sudo: a terminal is required to read the password\r\n")
		return 1
	}
	if h.notSudoer {
		io.WriteString(e.Stdout, "tester is not in the sudoers file.  This incident will be reported.\r\n")
		return 1
	}
	br := bufio.NewReader(e.Stdin)
	if h.sudoPassword != "" {
		ok := false
		for range 3 {
			io.WriteString(e.Stdout, SudoPrompt)
			line, err := br.ReadString('\n')
			if err != nil {
				return 1
			}
			pw := strings.TrimSuffix(line, "\n")
			h.mu.Lock()
			h.passwords = append(h.passwords, pw)
			h.mu.Unlock()
			if pw == h.sudoPassword {
				ok = true
				break
			}
			io.WriteString(e.Stdout, "\r\nSorry, try again.\r\n")
		}
		if !ok {
			io.WriteString(e.Stdout, "sudo: 3 incorrect password attempts\r\n")
			return 1
		}
		io.WriteString(e.Stdout, "\r\n")
	}
	if h.scriptOut != "" {
		io.WriteString(e.Stdout, h.scriptOut)
		return 1
	}
	switch cmd {
	case "sh " + stage + "/install.sh " + stage + " tester " + guard.SHA256():
		h.mu.Lock()
		got := h.files[stage+"/proxy-guard"]
		h.mu.Unlock()
		sum := sha256.Sum256(got)
		if hex.EncodeToString(sum[:]) != guard.SHA256() {
			io.WriteString(e.Stdout, "PROXY-INSTALL-ERR guard checksum mismatch after copying\r\n")
			return 1
		}
		io.WriteString(e.Stdout, "PROXY-INSTALL-OK\r\n")
	case "sh " + stage + "/uninstall.sh":
		io.WriteString(e.Stdout, "PROXY-UNINSTALL-OK\r\n")
	default:
		fmt.Fprintf(e.Stdout, "unexpected sudo command %q\r\n", cmd)
		return 1
	}
	return 0
}

func hostClient(t *testing.T, h *fakeHost) *ssh.Client {
	t.Helper()
	srv := sshtest.Start(t, sshtest.Options{Password: "pw", Exec: h.exec})
	c, err := ssh.Dial("tcp", srv.Addr, &ssh.ClientConfig{
		User:            "tester",
		Auth:            []ssh.AuthMethod{ssh.Password("pw")},
		HostKeyCallback: ssh.FixedHostKey(srv.HostKeys[0].PublicKey()),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func checkOutput(stat, sha, sudo string, dirs ...string) string {
	if len(dirs) == 0 {
		dirs = []string{"root:root:755", "root:root:755", "root:root:755"}
	}
	return fmt.Sprintf("STAT %s\nDIR /usr/local/sbin %s\nDIR /usr/local %s\nDIR /usr %s\nSHA %s\nSUDO %s\nOS-RELEASE\nID=ubuntu\nVERSION_ID=\"24.04\"\n",
		stat, dirs[0], dirs[1], dirs[2], sha, sudo)
}

func TestCheck(t *testing.T) {
	good := guard.SHA256()
	for _, tc := range []struct {
		name    string
		out     string
		usable  bool
		present bool
		problem string
	}{
		{"installed", checkOutput("root:root:755:regular file", good, "yes"), true, true, ""},
		{"not installed", checkOutput("", "", "no"), false, false, ""},
		{"no sudoers rule for this user", checkOutput("root:root:755:regular file", good, "no"), false, true, ""},
		{"changed", checkOutput("root:root:755:regular file", strings.Repeat("0", 64), "yes"), false, true, "differs"},
		{"unreadable", checkOutput("root:root:755:regular file", "", "yes"), false, true, "cannot read"},
		{"owned by user", checkOutput("tester:tester:755:regular file", good, "yes"), false, true, "not root:root 755"},
		{"group writable", checkOutput("root:root:775:regular file", good, "yes"), false, true, "mode 775"},
		{"symlink", checkOutput("root:root:777:symbolic link", good, "yes"), false, true, "not a regular file"},
		{"writable parent", checkOutput("root:root:755:regular file", good, "yes", "root:root:777", "root:root:755", "root:root:755"), false, true, "/usr/local/sbin"},
		{"parent owned by user", checkOutput("root:root:755:regular file", good, "yes", "root:root:755", "tester:root:755", "root:root:755"), false, true, "/usr/local "},
		{"only the old version", strings.Replace(checkOutput("", "", "no"), "SUDO no\n", "SUDO no\nOLD yes\n", 1), false, true, "older version"},
		{"old version beside this one", strings.Replace(checkOutput("root:root:755:regular file", good, "yes"), "SUDO yes\n", "SUDO yes\nOLD yes\n", 1), false, true, "older version"},
	} {
		h := &fakeHost{checkOut: tc.out}
		g, err := Check(context.Background(), hostClient(t, h))
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if g.Usable() != tc.usable || g.Present != tc.present || !strings.Contains(g.Problem, tc.problem) || (tc.problem == "" && g.Problem != "") {
			t.Errorf("%s: got %+v", tc.name, g)
		}
		if !strings.Contains(g.OSRelease, "ID=ubuntu") {
			t.Errorf("%s: os-release = %q", tc.name, g.OSRelease)
		}
	}
}

func TestInstallWithoutPassword(t *testing.T) {
	h := &fakeHost{}
	asked := false
	err := Install(context.Background(), hostClient(t, h), "tester", func(bool) (string, bool) { asked = true; return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if asked {
		t.Error("asked for a password sudo did not want")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, name := range []string{"proxy-guard", "proxy-sweep.service", "install.sh"} {
		if len(h.files[stage+"/"+name]) == 0 {
			t.Errorf("%s not uploaded", name)
		}
	}
	if string(h.files[stage+"/install.sh"]) != string(guard.InstallScript()) {
		t.Error("install.sh uploaded wrong")
	}
	if len(h.removed) != 1 {
		t.Errorf("staging folder removed %d times", len(h.removed))
	}
}

func TestInstallAsksForPasswordAgainWhenWrong(t *testing.T) {
	h := &fakeHost{sudoPassword: "s3cret"}
	var retries []bool
	answers := []string{"wrong", "s3cret"}
	err := Install(context.Background(), hostClient(t, h), "tester", func(retry bool) (string, bool) {
		retries = append(retries, retry)
		a := answers[0]
		answers = answers[1:]
		return a, true
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(retries) != "[false true]" {
		t.Errorf("retries = %v", retries)
	}
	if fmt.Sprint(h.passwords) != "[wrong s3cret]" {
		t.Errorf("sudo got %v", h.passwords)
	}
}

func TestInstallFailures(t *testing.T) {
	ctx := context.Background()
	t.Run("cancelled", func(t *testing.T) {
		h := &fakeHost{sudoPassword: "x"}
		err := Install(ctx, hostClient(t, h), "tester", func(bool) (string, bool) { return "", false })
		if !errors.Is(err, ErrCancelled) {
			t.Fatalf("err = %v", err)
		}
		if len(h.removed) != 1 {
			t.Error("staging folder left behind")
		}
	})
	t.Run("wrong three times", func(t *testing.T) {
		h := &fakeHost{sudoPassword: "x"}
		err := Install(ctx, hostClient(t, h), "tester", func(bool) (string, bool) { return "nope", true })
		var se *SudoError
		if !errors.As(err, &se) || !se.BadPassword() || se.NotSudoer() {
			t.Fatalf("err = %v", err)
		}
		if strings.Contains(err.Error(), "nope") {
			t.Error("the password appears in the error")
		}
	})
	t.Run("not a sudoer", func(t *testing.T) {
		err := Install(ctx, hostClient(t, &fakeHost{notSudoer: true}), "tester", nil)
		var se *SudoError
		if !errors.As(err, &se) || !se.NotSudoer() {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("script error", func(t *testing.T) {
		h := &fakeHost{scriptOut: "PROXY-INSTALL-ERR visudo rejected the sudoers rule\r\n"}
		err := Install(ctx, hostClient(t, h), "tester", nil)
		var se *ScriptError
		if !errors.As(err, &se) || se.Text != "visudo rejected the sudoers rule" {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("bad user name", func(t *testing.T) {
		if err := Install(ctx, hostClient(t, &fakeHost{}), "evil user", nil); err == nil {
			t.Fatal("accepted")
		}
	})
}

// sudo-rs (Ubuntu 25.10 and later) words its refusals differently.
func TestSudoMessages(t *testing.T) {
	for _, c := range []struct {
		out                    string
		notSudoer, badPassword bool
	}{
		{"Sorry, try again.\r\nsudo: 3 incorrect password attempts", false, true},
		{"Authentication failed, try again.\r\nsudo: maximum 3 incorrect authentication attempts", false, true},
		{"tester is not in the sudoers file.", true, false},
		{"Sorry, user tester may not run sudo on h.", true, false},
		{"User tester is not allowed to run sudo on h.", true, false},
		{"sudo: I'm sorry tester. I'm afraid I can't do that", true, false},
		{"sudo: unable to resolve host h", false, false},
	} {
		se := &SudoError{Output: c.out}
		if se.NotSudoer() != c.notSudoer || se.BadPassword() != c.badPassword {
			t.Errorf("%q: NotSudoer %v BadPassword %v", c.out, se.NotSudoer(), se.BadPassword())
		}
	}
	ctx := context.Background()
	_, err := GuardStatus(ctx, hostClient(t, &fakeHost{guardRC: 1, guardStderr: "sudo: interactive authentication is required\n"}))
	if !errors.Is(err, ErrNotInstalled) {
		t.Errorf("sudo-rs refusing: %v", err)
	}
	_, err = GuardStatus(ctx, hostClient(t, &fakeHost{guardRC: 1, guardStderr: "sudo: unable to resolve host h\n"}))
	if err == nil || errors.Is(err, ErrNotInstalled) {
		t.Errorf("other failure: %v", err)
	}
}

func TestUninstall(t *testing.T) {
	h := &fakeHost{}
	if err := Uninstall(context.Background(), hostClient(t, h), nil); err != nil {
		t.Fatal(err)
	}
	if len(h.files) != 1 || string(h.files[stage+"/uninstall.sh"]) != string(guard.UninstallScript()) {
		t.Errorf("uploaded %v", h.files)
	}
}

func TestStatusAndSweep(t *testing.T) {
	ctx := context.Background()
	st, err := GuardStatus(ctx, hostClient(t, &fakeHost{guardOut: "SESSION none\nLEFTOVER apt|create|/etc/apt/apt.conf.d/99proxy\nCLEAN no\n"}))
	if err != nil || st.Session != "" || st.Clean || len(st.Leftovers) != 1 {
		t.Errorf("status = %+v, %v", st, err)
	}
	st, err = GuardStatus(ctx, hostClient(t, &fakeHost{guardOut: "SESSION id=0123456789abcdef user=bob\nCLEAN yes\n"}))
	if err != nil || !strings.HasPrefix(st.Session, "id=0123") || !st.Clean {
		t.Errorf("status = %+v, %v", st, err)
	}
	_, err = GuardStatus(ctx, hostClient(t, &fakeHost{guardRC: 1, guardStderr: "sudo: a password is required\n"}))
	if !errors.Is(err, ErrNotInstalled) {
		t.Errorf("status without sudoers: %v", err)
	}

	if err := Sweep(ctx, hostClient(t, &fakeHost{guardOut: "SWEPT ok\n"})); err != nil {
		t.Error(err)
	}
	err = Sweep(ctx, hostClient(t, &fakeHost{guardOut: "ERR busy session=0123456789abcdef user=bob since=1\n", guardRC: 1}))
	var ge *GuardError
	if !errors.As(err, &ge) || ge.Code != "busy" {
		t.Errorf("sweep while busy: %v", err)
	}
	err = Sweep(ctx, hostClient(t, &fakeHost{guardRC: 1, guardStderr: "sudo: a password is required\n"}))
	if !errors.Is(err, ErrNotInstalled) {
		t.Errorf("sweep without sudoers: %v", err)
	}
}

// unwrapElevate turns the sudo-or-doas wrapper back into its sudo command.
func unwrapElevate(cmd string) string {
	const pre = "sh -c 'if command -v sudo >/dev/null 2>&1; then exec "
	rest, ok := strings.CutPrefix(cmd, pre)
	if !ok {
		return cmd
	}
	s, _, _ := strings.Cut(rest, "; else exec doas ")
	return s
}

func TestGuardCommand(t *testing.T) {
	want := "sh -c 'if command -v sudo >/dev/null 2>&1; then exec sudo -n " + guard.Path +
		" status; else exec doas -n " + guard.Path + " status; fi'"
	if got := GuardCommand("status"); got != want {
		t.Errorf("GuardCommand(status) = %q\nwant %q", got, want)
	}
	if got := unwrapElevate(StartCommand); got != "sudo -n "+guard.Path+" start" {
		t.Errorf("unwrap(StartCommand) = %q", got)
	}
	if !doasPromptRE.MatchString("doas (tester@alpine) password: ") {
		t.Error("doas prompt not recognised")
	}
	if !(&SudoError{Output: "doas: Authentication failed"}).BadPassword() {
		t.Error("doas wrong password not recognised")
	}
	if !(&SudoError{Output: "doas: Operation not permitted"}).NotSudoer() {
		t.Error("doas without a rule not recognised")
	}
}
