package desktop

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/sshtest"
	"github.com/lawless0910/LawBridge/internal/sysinfo"
)

// fakeRunHost runs the run tool's commands with the local sh (Git Bash on
// Windows), behind a fake sudo that wants pw.
type fakeRunHost struct {
	name string
	pw   string // "": sudo asks nothing

	mu    sync.Mutex
	asked int
}

func (f *fakeRunHost) exec(e *sshtest.Exec) uint32 {
	r := bufio.NewReader(e.Stdin)
	switch e.Command {
	case runUserCmd:
	case runSudoCmd:
		ok := f.pw == ""
		for try := 0; !ok && try < 3; try++ {
			f.mu.Lock()
			f.asked++
			f.mu.Unlock()
			io.WriteString(e.Stderr, sudoFilesPrompt)
			line, err := r.ReadString('\n')
			if err != nil {
				return 1
			}
			ok = strings.TrimSuffix(line, "\n") == f.pw
		}
		if !ok {
			io.WriteString(e.Stderr, "sudo: 3 incorrect password attempts\n")
			return 1
		}
		io.WriteString(e.Stderr, runReady+"\n")
	default:
		io.WriteString(e.Stderr, "unexpected command")
		return 127
	}
	sh, _ := exec.LookPath("sh")
	cmd := exec.Command(sh, "-c", runShell)
	cmd.Stdout = e.Stdout
	cmd.Env = append(os.Environ(), "HOSTTAG="+f.name)
	// Stdin by hand: with a plain reader, Wait would wait for the client
	// to close its side, which it does only after the exit status.
	in, _ := cmd.StdinPipe()
	if err := cmd.Start(); err != nil {
		return 255
	}
	go func() {
		io.Copy(in, r)
		in.Close()
	}()
	err := cmd.Wait()
	var x *exec.ExitError
	if errors.As(err, &x) {
		return uint32(x.ExitCode())
	}
	if err != nil {
		return 255
	}
	return 0
}

func needSh(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
}

// runTabs connects one tab to each host.
func runTabs(t *testing.T, hosts ...*fakeRunHost) (*Manager, *fakeUI, []string) {
	t.Helper()
	var srvs []*sshtest.Server
	for _, h := range hosts {
		srvs = append(srvs, sshtest.Start(t, sshtest.Options{Password: "pw", Exec: h.exec}))
	}
	m, ui, _ := setup(t, srvs[0])
	ui.answer = trustAndPassword("pw")
	var ids []string
	for _, s := range srvs {
		st, err := m.Connect(ConnectRequest{Target: quick(s), Cols: 80, Rows: 24})
		if err != nil {
			t.Fatal(err)
		}
		ui.waitState(st.ID, StateConnected)
		ids = append(ids, st.ID)
	}
	return m, ui, ids
}

func (u *fakeUI) runEnd(id string) (RunEnd, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	e, ok := u.runEnds[id]
	return e, ok
}

func (u *fakeUI) runText(id string) string {
	u.mu.Lock()
	defer u.mu.Unlock()
	if b := u.runOut[id]; b != nil {
		return b.String()
	}
	return ""
}

func (u *fakeUI) waitRunDone(t *testing.T, run string) {
	t.Helper()
	waitFor(t, "run done", func() bool {
		u.mu.Lock()
		defer u.mu.Unlock()
		for _, d := range u.runDone {
			if d == run {
				return true
			}
		}
		return false
	})
}

func TestRunManyServers(t *testing.T) {
	needSh(t)
	m, ui, ids := runTabs(t, &fakeRunHost{name: "web1"}, &fakeRunHost{name: "web2"})
	script := "echo \"hi from $HOSTTAG\"\r\necho oops >&2\r\nread x && echo \"stdin: $x\"\r\n[ \"$HOSTTAG\" = web1 ]\r\n"
	r, err := m.RunStart(RunRequest{Tabs: append(ids, ids[0]), Script: script})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Targets) != 2 || r.Targets[0].Tab != ids[0] {
		t.Fatalf("targets %+v", r.Targets)
	}
	ui.waitRunDone(t, r.ID)
	for i, want := range []string{"web1", "web2"} {
		out := ui.runText(ids[i])
		if !strings.Contains(out, "hi from "+want+"\n") || !strings.Contains(out, "oops\n") || strings.Contains(out, "stdin:") {
			t.Errorf("%s output %q", want, out)
		}
	}
	if e, _ := ui.runEnd(ids[0]); e.Status != RunOK || e.Code != 0 {
		t.Errorf("web1 %+v", e)
	}
	if e, _ := ui.runEnd(ids[1]); e.Status != RunFailed || e.Code != 1 {
		t.Errorf("web2 %+v", e)
	}
}

func TestRunExitAndSyntax(t *testing.T) {
	needSh(t)
	m, ui, ids := runTabs(t, &fakeRunHost{name: "a"})
	for _, c := range []struct {
		script string
		status string
		code   int
	}{
		{"echo one\nexit 7\necho never", RunFailed, 7},
		{"cat <<EOF\nheredoc ) works\nEOF", RunOK, 0},
		{"if then fi", RunFailed, 2},
	} {
		r, err := m.RunStart(RunRequest{Tabs: ids, Script: c.script})
		if err != nil {
			t.Fatal(err)
		}
		ui.waitRunDone(t, r.ID)
		e, _ := ui.runEnd(ids[0])
		if e.Status != c.status || e.Code != c.code {
			t.Errorf("%q: %+v, output %q", c.script, e, ui.runText(ids[0]))
		}
	}
	if !strings.Contains(ui.runText(ids[0]), "heredoc ) works") || strings.Contains(ui.runText(ids[0]), "never") {
		t.Errorf("output %q", ui.runText(ids[0]))
	}
}

func TestRunStop(t *testing.T) {
	needSh(t)
	m, ui, ids := runTabs(t, &fakeRunHost{name: "a"})
	r, err := m.RunStart(RunRequest{Tabs: ids, Script: "sh -c 'sleep 30 & echo child $!; wait'\necho after"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "started", func() bool { return strings.Contains(ui.runText(ids[0]), "child ") })
	var child string
	fmt.Sscanf(ui.runText(ids[0]), "child %s", &child)
	begin := time.Now()
	m.RunStop(r.ID)
	ui.waitRunDone(t, r.ID)
	e, _ := ui.runEnd(ids[0])
	if e.Status != RunCancelled && e.Status != RunFailed {
		t.Errorf("end %+v", e)
	}
	if time.Since(begin) > 8*time.Second || strings.Contains(ui.runText(ids[0]), "after") {
		t.Errorf("not stopped: %v, %q", time.Since(begin), ui.runText(ids[0]))
	}
	// The grandchild is gone too (where /proc tells; it is TERMed at once).
	if runtime.GOOS == "linux" {
		waitFor(t, "sleep killed", func() bool {
			b, err := os.ReadFile("/proc/" + child + "/stat")
			return err != nil || strings.Contains(string(b), ") Z ")
		})
	}
}

func TestRunSudoAsksOnce(t *testing.T) {
	needSh(t)
	h1, h2, h3 := &fakeRunHost{name: "a", pw: "s3"}, &fakeRunHost{name: "b", pw: "s3"}, &fakeRunHost{name: "c"}
	m, ui, ids := runTabs(t, h1, h2, h3)
	var mu sync.Mutex
	asked, typo := 0, true
	ui.answer = func(p PromptRequest) (bool, []string) {
		mu.Lock()
		defer mu.Unlock()
		asked++
		if typo { // the first answer is a typo: asked again
			typo = false
			return true, []string{"s4"}
		}
		return true, []string{"s3"}
	}
	r, err := m.RunStart(RunRequest{Tabs: ids, Script: "echo root $HOSTTAG", Sudo: true})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitRunDone(t, r.ID)
	for _, id := range ids {
		if e, _ := ui.runEnd(id); e.Status != RunOK {
			t.Errorf("%s: %+v %q", id, e, ui.runText(id))
		}
	}
	if asked != 2 {
		t.Errorf("asked %d times", asked)
	}
}

func TestRunSudoOtherPassword(t *testing.T) {
	needSh(t)
	h1, h2 := &fakeRunHost{name: "a", pw: "s3"}, &fakeRunHost{name: "b", pw: "other"}
	m, ui, ids := runTabs(t, h1, h2)
	asked := 0
	ui.answer = func(p PromptRequest) (bool, []string) { asked++; return true, []string{"s3"} }
	// Run on h1 first so that the password is known good before h2 tries it.
	r, err := m.RunStart(RunRequest{Tabs: ids, Script: "sleep 1; echo ok", Sudo: true})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitRunDone(t, r.ID)
	e1, _ := ui.runEnd(ids[0])
	e2, _ := ui.runEnd(ids[1])
	if e1.Status != RunOK || e2.Status != RunError || e2.Error == "" {
		t.Errorf("ends %+v %+v (asked %d)", e1, e2, asked)
	}
}

func TestRunSudoCancelled(t *testing.T) {
	needSh(t)
	m, ui, ids := runTabs(t, &fakeRunHost{name: "a", pw: "s3"}, &fakeRunHost{name: "b", pw: "s3"})
	ui.answer = func(p PromptRequest) (bool, []string) { return false, nil }
	r, err := m.RunStart(RunRequest{Tabs: ids, Script: "echo x", Sudo: true})
	if err != nil {
		t.Fatal(err)
	}
	ui.waitRunDone(t, r.ID)
	for _, id := range ids {
		if e, _ := ui.runEnd(id); e.Status != RunCancelled {
			t.Errorf("%+v", e)
		}
	}
}

func TestRunStartRefuses(t *testing.T) {
	srv := sshtest.Start(t, sshtest.Options{Password: "pw"})
	m, ui, _ := setup(t, srv)
	ui.answer = trustAndPassword("pw")
	st, _ := m.Connect(ConnectRequest{Target: quick(srv), Cols: 80, Rows: 24})
	ui.waitState(st.ID, StateConnected)
	for _, req := range []RunRequest{
		{Tabs: []string{st.ID}, Script: "  \n"},
		{Tabs: nil, Script: "id"},
		{Tabs: []string{"nope"}, Script: "id"},
		{Tabs: []string{st.ID}, Script: strings.Repeat("x", 300<<10)},
	} {
		if _, err := m.RunStart(req); err == nil {
			t.Errorf("accepted %+v", req.Tabs)
		}
	}
}

func TestRunOutput(t *testing.T) {
	var mu sync.Mutex
	var got []string
	o := &runOutput{emit: func(s string) { mu.Lock(); got = append(got, s); mu.Unlock() }}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() { o.pump(pr); close(done) }()
	pw.Write([]byte("a\xe1\xbb")) // "aệ" cut in the middle of ệ
	time.Sleep(3 * runFlushEvery)
	pw.Write([]byte("\x87\n"))
	pw.Write([]byte(strings.Repeat("z", runOutputLimit)))
	pw.Close()
	<-done
	all := strings.Join(got, "")
	if !strings.HasPrefix(all, "aệ\n") || len(got) < 2 || got[0] != "a" {
		t.Errorf("chunks %q…", got[0])
	}
	if int64(len(all)) != runOutputLimit || o.dropped != 5 {
		t.Errorf("sent %d, dropped %d", len(all), o.dropped)
	}
}

func TestNetCheckStart(t *testing.T) {
	needSh(t)
	m, ui, ids := runTabs(t, &fakeRunHost{name: "a"})
	if _, err := m.NetCheckStart(ids[0], sysinfo.NetCheck{Kind: sysinfo.CheckPing, Target: "-f"}, false); err == nil {
		t.Fatal("bad target accepted")
	}
	r, err := m.NetCheckStart(ids[0], sysinfo.NetCheck{Kind: sysinfo.CheckRoute}, false)
	if err != nil {
		t.Fatal(err)
	}
	ui.waitRunDone(t, r.ID)
	if out := ui.runText(ids[0]); !strings.Contains(out, "== ") {
		t.Errorf("output %q", out)
	}
}
