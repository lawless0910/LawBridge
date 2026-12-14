// Package sshtest runs an in-process SSH server with a fake shell, for
// tests. It listens on 127.0.0.1 only and never executes real commands.
//
// Exec requests go to Options.Exec, when set. Remote forwards
// ("tcpip-forward") listen on 127.0.0.1 only and hand each connection to
// the client as a "forwarded-tcpip" channel.
//
// Fake shell commands (type them followed by Enter):
//
//	exit [N]   exit with status N (default 0)
//	size       print the current PTY size as COLSxROWS
//	flood N    print N bytes of 'x'
//	drop       close the TCP connection abruptly
//	anything   print "you said: anything"
package sshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Options configures the server. At least one auth method must be enabled.
type Options struct {
	Password       string          // accepted password; "" disables password auth
	KbdPassword    string          // accepted keyboard-interactive answer; "" disables it
	AuthorizedKeys []ssh.PublicKey // accepted public keys
	HostKeys       []ssh.Signer    // nil: one fresh ed25519 key

	// Exec runs "exec" requests; nil refuses them. It returns the exit
	// status. Stdin ends when the client closes its side.
	Exec func(e *Exec) uint32
	// RefuseForward, if set, refuses remote forwards on the ports it
	// returns true for.
	RefuseForward func(port int) bool
	// DirectTCPIP lets clients open "direct-tcpip" channels (what a
	// ProxyJump uses): the server dials the requested address.
	DirectTCPIP bool
	// SFTP, if set, serves the "sftp" subsystem from these handlers (for
	// example sftp.InMemHandler(), shared by every connection).
	SFTP *sftp.Handlers
}

// Exec is one "exec" request.
type Exec struct {
	Command string
	PTY     bool // a pty-req came first
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// Server is a running test server.
type Server struct {
	Addr     string
	HostKeys []ssh.Signer

	ln   net.Listener
	cfg  *ssh.ServerConfig
	opts Options
	mu   sync.Mutex
	evs  []string
	conn map[net.Conn]struct{}
	wg   sync.WaitGroup
}

// NewHostKey returns a fresh ed25519 host key.
func NewHostKey(t testing.TB) ssh.Signer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Start starts a server and registers cleanup with t.
func Start(t testing.TB, o Options) *Server {
	t.Helper()
	s := &Server{HostKeys: o.HostKeys, opts: o, conn: map[net.Conn]struct{}{}}
	if len(s.HostKeys) == 0 {
		s.HostKeys = []ssh.Signer{NewHostKey(t)}
	}
	cfg := &ssh.ServerConfig{}
	if o.Password != "" {
		cfg.PasswordCallback = func(_ ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if string(pw) == o.Password {
				s.record("auth password ok")
				return nil, nil
			}
			s.record("auth password fail")
			return nil, errors.New("wrong password")
		}
	}
	if o.KbdPassword != "" {
		cfg.KeyboardInteractiveCallback = func(_ ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			ans, err := client("sshtest", "Test instruction", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(ans) == 1 && ans[0] == o.KbdPassword {
				s.record("auth kbd ok")
				return nil, nil
			}
			s.record("auth kbd fail")
			return nil, errors.New("wrong answer")
		}
	}
	if len(o.AuthorizedKeys) > 0 {
		cfg.PublicKeyCallback = func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			for _, k := range o.AuthorizedKeys {
				if bytes.Equal(k.Marshal(), key.Marshal()) {
					s.record("auth publickey ok " + ssh.FingerprintSHA256(key))
					return nil, nil
				}
			}
			s.record("auth publickey fail " + ssh.FingerprintSHA256(key))
			return nil, errors.New("unknown key")
		}
	}
	for _, k := range s.HostKeys {
		cfg.AddHostKey(k)
	}
	s.cfg = cfg

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.ln, s.Addr = ln, ln.Addr().String()
	s.wg.Go(s.accept)
	t.Cleanup(s.Close)
	return s
}

// Port is the TCP port the server listens on.
func (s *Server) Port() int {
	_, p, _ := net.SplitHostPort(s.Addr)
	n, _ := strconv.Atoi(p)
	return n
}

// Close stops the server and drops all connections.
func (s *Server) Close() {
	s.ln.Close()
	s.DropConnections()
	s.wg.Wait()
}

// DropConnections closes every client TCP connection abruptly.
func (s *Server) DropConnections() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conn {
		c.Close()
	}
}

func (s *Server) record(ev string) {
	s.mu.Lock()
	s.evs = append(s.evs, ev)
	s.mu.Unlock()
}

// Events returns everything recorded so far.
func (s *Server) Events() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.evs...)
}

// WaitEvent waits up to 5s for an event starting with prefix.
func (s *Server) WaitEvent(t testing.TB, prefix string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		for _, e := range s.Events() {
			if strings.HasPrefix(e, prefix) {
				return e
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no server event %q; got %q", prefix, s.Events())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *Server) accept() {
	for {
		nc, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conn[nc] = struct{}{}
		s.mu.Unlock()
		s.wg.Go(func() {
			defer func() {
				s.mu.Lock()
				delete(s.conn, nc)
				s.mu.Unlock()
				nc.Close()
			}()
			s.serveConn(nc)
		})
	}
}

func (s *Server) serveConn(nc net.Conn) {
	sconn, chans, reqs, err := ssh.NewServerConn(nc, s.cfg)
	if err != nil {
		s.record("handshake fail")
		return
	}
	defer sconn.Close()
	fw := &forwards{lns: map[string]net.Listener{}}
	defer fw.closeAll()
	go func() {
		for req := range reqs {
			s.record("global " + req.Type)
			ok := false
			switch req.Type {
			case "keepalive@openssh.com":
				ok = true
			case "tcpip-forward":
				ok = s.forward(sconn, fw, req.Payload)
			case "cancel-tcpip-forward":
				var p struct {
					Addr string
					Port uint32
				}
				if ssh.Unmarshal(req.Payload, &p) == nil {
					ok = fw.close(net.JoinHostPort(p.Addr, strconv.Itoa(int(p.Port))))
					s.record(fmt.Sprintf("forward closed %s:%d", p.Addr, p.Port))
				}
			}
			if req.WantReply {
				req.Reply(ok, nil)
			}
		}
	}()
	var wg sync.WaitGroup
	for nch := range chans {
		if nch.ChannelType() == "direct-tcpip" && s.opts.DirectTCPIP {
			wg.Go(func() { s.directTCPIP(nch) })
			continue
		}
		if nch.ChannelType() != "session" {
			s.record("reject channel " + nch.ChannelType())
			nch.Reject(ssh.UnknownChannelType, "only session channels")
			continue
		}
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		wg.Go(func() { s.session(ch, creqs, nc) })
	}
	wg.Wait()
}

// directTCPIP connects a "direct-tcpip" channel to the address it names.
func (s *Server) directTCPIP(nch ssh.NewChannel) {
	var p struct {
		Host       string
		Port       uint32
		OriginHost string
		OriginPort uint32
	}
	if err := ssh.Unmarshal(nch.ExtraData(), &p); err != nil {
		nch.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(int(p.Port)))
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		s.record("direct-tcpip failed " + addr)
		nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nch.Accept()
	if err != nil {
		c.Close()
		return
	}
	s.record("direct-tcpip " + addr)
	go ssh.DiscardRequests(reqs)
	go func() {
		io.Copy(ch, c)
		ch.CloseWrite()
	}()
	io.Copy(c, ch)
	c.Close()
	ch.Close()
}

// forwards are one connection's remote-forward listeners.
type forwards struct {
	mu  sync.Mutex
	lns map[string]net.Listener
}

func (f *forwards) add(addr string, ln net.Listener) {
	f.mu.Lock()
	f.lns[addr] = ln
	f.mu.Unlock()
}

func (f *forwards) close(addr string) bool {
	f.mu.Lock()
	ln := f.lns[addr]
	delete(f.lns, addr)
	f.mu.Unlock()
	if ln == nil {
		return false
	}
	ln.Close()
	return true
}

func (f *forwards) closeAll() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for a, ln := range f.lns {
		ln.Close()
		delete(f.lns, a)
	}
}

// forward serves a "tcpip-forward" request: like sshd with GatewayPorts
// off, it binds loopback whatever address was asked for, and it records
// the address asked for so tests can check it.
func (s *Server) forward(sconn *ssh.ServerConn, fw *forwards, payload []byte) bool {
	var p struct {
		Addr string
		Port uint32
	}
	if ssh.Unmarshal(payload, &p) != nil || p.Port == 0 || p.Port > 65535 {
		return false
	}
	if s.opts.RefuseForward != nil && s.opts.RefuseForward(int(p.Port)) {
		s.record(fmt.Sprintf("forward refused %s:%d", p.Addr, p.Port))
		return false
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(p.Port))))
	if err != nil {
		s.record(fmt.Sprintf("forward failed %s:%d", p.Addr, p.Port))
		return false
	}
	s.record(fmt.Sprintf("forward %s:%d", p.Addr, p.Port))
	fw.add(net.JoinHostPort(p.Addr, strconv.Itoa(int(p.Port))), ln)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.forwardConn(sconn, p.Addr, p.Port, c)
		}
	}()
	return true
}

func (s *Server) forwardConn(sconn *ssh.ServerConn, addr string, port uint32, c net.Conn) {
	defer c.Close()
	ra := c.RemoteAddr().(*net.TCPAddr)
	ch, reqs, err := sconn.OpenChannel("forwarded-tcpip", ssh.Marshal(struct {
		Addr       string
		Port       uint32
		OriginAddr string
		OriginPort uint32
	}{addr, port, ra.IP.String(), uint32(ra.Port)}))
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	defer ch.Close()
	done := make(chan struct{})
	go func() {
		io.Copy(c, ch)
		if tc, ok := c.(*net.TCPConn); ok {
			tc.CloseWrite()
		}
		close(done)
	}()
	io.Copy(ch, c)
	ch.CloseWrite()
	<-done
}

type ptySize struct {
	mu         sync.Mutex
	cols, rows uint32
	pty        bool
}

func (s *Server) session(ch ssh.Channel, reqs <-chan *ssh.Request, nc net.Conn) {
	defer ch.Close()
	size := &ptySize{cols: 80, rows: 24}
	started := make(chan struct{})
	var startOnce sync.Once
	reqsDone := make(chan struct{})
	var execCmd string   // written before started is closed
	var subsystem string // likewise
	go func() {
		defer close(reqsDone)
		for req := range reqs {
			ok := true
			switch req.Type {
			case "pty-req":
				var p struct {
					Term       string
					Cols, Rows uint32
					W, H       uint32
					Modes      string
				}
				if ssh.Unmarshal(req.Payload, &p) != nil {
					ok = false
					break
				}
				size.mu.Lock()
				size.cols, size.rows, size.pty = p.Cols, p.Rows, true
				size.mu.Unlock()
				s.record(fmt.Sprintf("pty %s %dx%d", p.Term, p.Cols, p.Rows))
			case "window-change":
				var w struct{ Cols, Rows, W, H uint32 }
				if ssh.Unmarshal(req.Payload, &w) != nil {
					ok = false
					break
				}
				size.mu.Lock()
				size.cols, size.rows = w.Cols, w.Rows
				size.mu.Unlock()
				s.record(fmt.Sprintf("window-change %dx%d", w.Cols, w.Rows))
			case "env":
				var e struct{ Name, Value string }
				if ssh.Unmarshal(req.Payload, &e) == nil {
					s.record("env " + e.Name + "=" + e.Value)
				}
			case "shell":
				s.record("shell")
				startOnce.Do(func() { close(started) })
			case "exec":
				var e struct{ Command string }
				if ssh.Unmarshal(req.Payload, &e) != nil || s.opts.Exec == nil {
					s.record("exec refused " + e.Command)
					ok = false
					break
				}
				s.record("exec " + e.Command)
				startOnce.Do(func() {
					execCmd = e.Command
					close(started)
				})
			case "subsystem":
				var sub struct{ Name string }
				if ssh.Unmarshal(req.Payload, &sub) != nil || sub.Name != "sftp" || s.opts.SFTP == nil {
					s.record("subsystem refused " + sub.Name)
					ok = false
					break
				}
				s.record("subsystem sftp")
				startOnce.Do(func() {
					subsystem = sub.Name
					close(started)
				})
			default:
				s.record("request " + req.Type)
				ok = false
			}
			if req.WantReply {
				req.Reply(ok, nil)
			}
		}
	}()
	select {
	case <-started:
	case <-reqsDone: // the client closed the channel; did it start anything first?
		select {
		case <-started:
		default:
			return
		}
	case <-time.After(10 * time.Second):
		return
	}

	if subsystem == "sftp" {
		srv := sftp.NewRequestServer(ch, *s.opts.SFTP)
		srv.Serve()
		srv.Close()
		return
	}
	if execCmd != "" {
		size.mu.Lock()
		pty := size.pty
		size.mu.Unlock()
		code := s.opts.Exec(&Exec{Command: execCmd, PTY: pty, Stdin: ch, Stdout: ch, Stderr: ch.Stderr()})
		s.record(fmt.Sprintf("exec exit %d", code))
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
		return
	}

	io.WriteString(ch, "welcome to sshtest\r\n$ ")
	buf := make([]byte, 1024)
	var line []byte
	for {
		n, err := ch.Read(buf)
		for _, b := range buf[:n] {
			switch b {
			case '\r', '\n':
				io.WriteString(ch, "\r\n")
				if done := s.run(ch, string(line), size, nc); done {
					return
				}
				line = line[:0]
				io.WriteString(ch, "$ ")
			case 0x7f, 0x08:
				if len(line) > 0 {
					line = line[:len(line)-1]
					io.WriteString(ch, "\b \b")
				}
			default:
				line = append(line, b)
				ch.Write([]byte{b})
			}
		}
		if err != nil {
			return
		}
	}
}

// run executes one fake command; it returns true when the session ended.
func (s *Server) run(ch ssh.Channel, line string, size *ptySize, nc net.Conn) bool {
	f := strings.Fields(line)
	if len(f) == 0 {
		return false
	}
	switch f[0] {
	case "exit":
		code := 0
		if len(f) > 1 {
			code, _ = strconv.Atoi(f[1])
		}
		s.record(fmt.Sprintf("exit %d", code))
		ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
		return true
	case "size":
		size.mu.Lock()
		fmt.Fprintf(ch, "%dx%d\r\n", size.cols, size.rows)
		size.mu.Unlock()
	case "flood":
		n := 0
		if len(f) > 1 {
			n, _ = strconv.Atoi(f[1])
		}
		chunk := bytes.Repeat([]byte("x"), 4096)
		for n > 0 {
			k := min(n, len(chunk))
			if _, err := ch.Write(chunk[:k]); err != nil {
				return true
			}
			n -= k
		}
		io.WriteString(ch, "\r\nflood done\r\n")
	case "drop":
		s.record("drop")
		nc.Close()
		return true
	default:
		fmt.Fprintf(ch, "you said: %s\r\n", line)
	}
	return false
}
