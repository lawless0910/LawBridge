package desktop

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawOps/internal/netcfg"
	"github.com/lawless0910/LawOps/internal/sshx"
)

// The network tool. It runs on a root shell: sh through sudo on the
// tab's connection, started when the tool opens (sudo asks for the
// password then, if it wants one) and closed with the tool or the
// connection. Nothing is installed; the scripts come over stdin.

const (
	rootReady   = "ROOT-READY"
	sshConnMark = "SSHC "
)

// rootShellCmd notes $SSH_CONNECTION (sudo drops it), then becomes a
// root sh reading commands from stdin. Already root: no sudo.
const rootShellCmd = `sh -c 'echo "` + sshConnMark + `$SSH_CONNECTION" >&2; if [ "$(id -u)" = 0 ]; then echo ` + rootReady + ` >&2; exec sh -s; fi; LC_ALL=C exec sudo -S -p ` + sudoFilesPrompt + ` sh -c "echo ` + rootReady + ` >&2; exec sh -s"'`

type rootShell struct {
	mu      sync.Mutex
	s       *sudoSession
	out     *bufio.Reader
	of      *sshx.Client
	sshConn string
	dead    bool
}

func startRootShell(ctx context.Context, c *sshx.Client, t *tab) (*rootShell, error) {
	s, err := startSudo(ctx, c.Client, rootShellCmd, rootReady, "", "", t.sudoPassword(ctx, "Mở công cụ"))
	if err != nil {
		return nil, err
	}
	r := &rootShell{s: s, out: bufio.NewReaderSize(s.stdout, 64<<10), of: c}
	for _, l := range strings.Split(s.early, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), strings.TrimSpace(sshConnMark)); ok {
			r.sshConn = strings.TrimSpace(v)
		}
	}
	return r, nil
}

// errShellLost is the root shell ending under a command, as when the SSH
// connection drops.
var errShellLost = errors.New("mất kết nối tới server")

// Run runs script in a subshell and returns what it printed (stdout and
// stderr together).
func (r *rootShell) Run(ctx context.Context, script string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dead {
		return "", errShellLost
	}
	b := make([]byte, 8)
	rand.Read(b)
	mark := "END-" + hex.EncodeToString(b)
	if _, err := fmt.Fprintf(r.s.stdin, "(\n%s\n) </dev/null 2>&1; echo; echo %s $?\n", script, mark); err != nil {
		r.kill()
		return "", errShellLost
	}
	type res struct {
		out string
		err error
	}
	done := make(chan res, 1)
	go func() {
		var out strings.Builder
		for {
			line, err := r.out.ReadString('\n')
			if strings.HasPrefix(line, mark+" ") {
				s := strings.TrimSuffix(out.String(), "\n") // the echo before the mark
				code := strings.TrimSpace(strings.TrimPrefix(line, mark))
				if code != "0" {
					done <- res{s, fmt.Errorf("lệnh trên server dừng với mã %s", code)}
				} else {
					done <- res{s, nil}
				}
				return
			}
			out.WriteString(line)
			if err != nil {
				done <- res{out.String(), errShellLost}
				return
			}
		}
	}()
	select {
	case x := <-done:
		if x.err == errShellLost {
			r.kill()
		}
		return x.out, x.err
	case <-ctx.Done():
		r.kill() // the reader is mid-output: the shell cannot be reused
		return "", ctx.Err()
	}
}

func (r *rootShell) kill() {
	r.dead = true
	r.s.sess.Close()
}

func (r *rootShell) Close() {
	r.s.stdin.Close()
	r.s.sess.Close()
}

// toolShell returns the tab's root shell, starting one if needed.
func (t *tab) toolShell(ctx context.Context) (*rootShell, error) {
	t.mu.Lock()
	c := t.client
	t.mu.Unlock()
	if c == nil {
		return nil, errNoTab
	}
	t.toolMu.Lock()
	defer t.toolMu.Unlock()
	if t.root != nil && t.root.of == c && !t.root.dead {
		return t.root, nil
	}
	t.dropTool()
	r, err := startRootShell(ctx, c, t)
	if err != nil {
		return nil, err
	}
	t.root = r
	return r, nil
}

// toolOpen notes that a tool is open on this tab. Tools share the root
// shell; it stays until the last of them closes (toolClose), so closing
// one tool does not cut another one off.
func (t *tab) toolOpen(name string) {
	t.toolMu.Lock()
	if t.tools == nil {
		t.tools = map[string]bool{}
	}
	t.tools[name] = true
	t.toolMu.Unlock()
}

// toolClose notes that a tool closed; the last one closes the root shell.
func (m *Manager) toolClose(id, name string) {
	t, err := m.get(id)
	if err != nil {
		return
	}
	t.toolMu.Lock()
	delete(t.tools, name)
	if len(t.tools) == 0 {
		t.dropTool()
	}
	t.toolMu.Unlock()
}

// dropTool closes the root shell; toolMu is held.
func (t *tab) dropTool() {
	if t.root != nil {
		t.root.Close()
	}
	t.root, t.netSnap = nil, nil
}

// netRead reads the server's network configuration.
func (t *tab) netRead(ctx context.Context) (*netcfg.Snapshot, error) {
	r, err := t.toolShell(ctx)
	if err != nil {
		return nil, err
	}
	out, err := r.Run(ctx, netcfg.GatherScript)
	if err != nil && err != errShellLost && !strings.Contains(out, "@@end") {
		return nil, fmt.Errorf("không đọc được cấu hình mạng: %v %s", err, lastLine(out))
	}
	if err == errShellLost {
		return nil, err
	}
	s, err := netcfg.Parse(out, r.sshConn)
	if err != nil {
		return nil, err
	}
	t.toolMu.Lock()
	t.netSnap = s
	t.toolMu.Unlock()
	return s, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return s
}

// NetOpen opens the network tool on a tab: sudo (asking for the password
// if it wants one), then the configuration.
func (m *Manager) NetOpen(id string) (netcfg.Info, error) {
	t, err := m.get(id)
	if err != nil {
		return netcfg.Info{}, err
	}
	t.toolOpen("net")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	s, err := t.netRead(ctx)
	if err != nil {
		return netcfg.Info{}, err
	}
	return s.Info, nil
}

// NetPreview is what applying want would change, for the person to read
// before saying yes.
type NetPreview struct {
	Text     string   `json:"text"`
	Warnings []string `json:"warnings"`
}

// NetPreview works out the change from the configuration NetOpen read.
func (m *Manager) NetPreview(id string, want []netcfg.Iface) (NetPreview, error) {
	t, err := m.get(id)
	if err != nil {
		return NetPreview{}, err
	}
	t.toolMu.Lock()
	s := t.netSnap
	t.toolMu.Unlock()
	if s == nil {
		return NetPreview{}, errors.New("hãy mở lại công cụ mạng")
	}
	p, err := s.Plan(want)
	if err != nil {
		return NetPreview{}, err
	}
	return NetPreview{Text: p.Preview(), Warnings: p.Warnings}, nil
}

// NetResult is the outcome of NetApply.
type NetResult struct {
	Info   netcfg.Info `json:"info"`
	Output string      `json:"output"`
	Lost   bool        `json:"lost"` // the connection dropped; the change goes on on the server
}

// NetApply reads the configuration again, refuses if it changed since
// version (someone else edited it), and applies want.
func (m *Manager) NetApply(id string, want []netcfg.Iface, version string) (NetResult, error) {
	t, err := m.get(id)
	if err != nil {
		return NetResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s, err := t.netRead(ctx)
	if err != nil {
		return NetResult{}, err
	}
	if s.Info.Version != version {
		return NetResult{Info: s.Info}, errors.New("cấu hình mạng trên server vừa thay đổi; đã tải lại, hãy xem và sửa lại")
	}
	p, err := s.Plan(want)
	if err != nil {
		return NetResult{}, err
	}
	r, err := t.toolShell(ctx)
	if err != nil {
		return NetResult{}, err
	}
	out, err := r.Run(ctx, p.Script())
	if err == errShellLost {
		return NetResult{Output: out, Lost: true}, nil
	}
	if err == nil {
		err = netcfg.Outcome(out)
	}
	if err != nil {
		return NetResult{Output: out}, err
	}
	res := NetResult{Output: out}
	if s, rerr := t.netRead(ctx); rerr == nil {
		res.Info = s.Info
	} else if rerr == errShellLost {
		res.Lost = true
	}
	return res, nil
}

// NetClose closes the network tool (and the root shell if no other tool
// is open).
func (m *Manager) NetClose(id string) { m.toolClose(id, "net") }
