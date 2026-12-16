package desktop

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// SSH tunnels on a tab's connection: local forwards (ssh -L) and a SOCKS
// proxy (ssh -D). Their ports listen on 127.0.0.1 only, never on another
// address. A tunnel lives as long as its tab or until stopped: when the
// connection drops and comes back, new connections use the new one.

// tunnelBind is the only address a tunnel listens on.
const tunnelBind = "127.0.0.1"

// Tunnel kinds (TunnelSpec.Kind), as the saved tunnels name them.
const (
	TunnelLocal = "local"
	TunnelSocks = "socks"
)

// TunnelSpec is a tunnel to run.
type TunnelSpec struct {
	ID       string `json:"id"` // a saved tunnel's; "" for one made up now
	Name     string `json:"name,omitempty"`
	Kind     string `json:"kind"`
	Port     int    `json:"port"`                // here; 0 picks a free one
	Host     string `json:"host,omitempty"`      // local: as the server sees it
	HostPort int    `json:"host_port,omitempty"` // local
}

// TunnelInfo is a running tunnel.
type TunnelInfo struct {
	TunnelSpec
	Addr      string `json:"addr"`  // where it listens
	Conns     int    `json:"conns"` // open now
	Total     int    `json:"total"` // since it started
	In        int64  `json:"in"`    // bytes that came from the server side
	Out       int64  `json:"out"`   // bytes sent to it
	Failed    int    `json:"failed"`
	LastError string `json:"last_error,omitempty"`
	Since     int64  `json:"since"` // unix ms
}

type sshTunnel struct {
	spec  TunnelSpec
	ln    net.Listener
	since time.Time
	in    atomic.Int64
	out   atomic.Int64

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	total   int
	open    int // clients connected now
	failed  int
	lastErr string
	stopped bool
}

func checkTunnel(s *TunnelSpec) error {
	s.Host = strings.TrimSpace(s.Host)
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Errorf("cổng trên máy này không hợp lệ: %d", s.Port)
	}
	switch s.Kind {
	case TunnelLocal:
		if s.Host == "" || len(s.Host) > 253 || strings.HasPrefix(s.Host, "-") ||
			strings.ContainsFunc(s.Host, func(r rune) bool {
				return !(r == '.' || r == '-' || r == '_' || r == ':' || r == '%' ||
					(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9'))
			}) {
			return fmt.Errorf("máy đích không hợp lệ: %q", s.Host)
		}
		if s.HostPort < 1 || s.HostPort > 65535 {
			return fmt.Errorf("cổng đích không hợp lệ: %d", s.HostPort)
		}
	case TunnelSocks:
		s.Host, s.HostPort = "", 0
	default:
		return fmt.Errorf("loại tunnel không rõ: %q", s.Kind)
	}
	return nil
}

// TunnelStart starts a tunnel on a connected tab.
func (m *Manager) TunnelStart(id string, s TunnelSpec) (TunnelInfo, error) {
	t, err := m.get(id)
	if err != nil {
		return TunnelInfo{}, err
	}
	if err := checkTunnel(&s); err != nil {
		return TunnelInfo{}, err
	}
	if t.sshClient() == nil {
		return TunnelInfo{}, errNoTab
	}
	if s.ID == "" {
		b := make([]byte, 6)
		rand.Read(b)
		s.ID = "t" + hex.EncodeToString(b)
	}
	t.tunMu.Lock()
	defer t.tunMu.Unlock()
	for _, x := range t.tunnels {
		if x.spec.ID == s.ID {
			return TunnelInfo{}, errors.New("tunnel này đang chạy")
		}
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(tunnelBind, strconv.Itoa(s.Port)))
	if err != nil {
		if s.Port != 0 {
			return TunnelInfo{}, fmt.Errorf("không mở được cổng %d trên máy này (đang có chương trình khác dùng?): %w", s.Port, err)
		}
		return TunnelInfo{}, err
	}
	s.Port = ln.Addr().(*net.TCPAddr).Port
	tu := &sshTunnel{spec: s, ln: ln, since: time.Now(), conns: map[net.Conn]struct{}{}}
	if t.tunnels == nil {
		t.tunnels = map[string]*sshTunnel{}
	}
	t.tunnels[s.ID] = tu
	go t.tunAccept(tu)
	return tu.info(), nil
}

// TunnelStop stops a tunnel and the connections through it.
func (m *Manager) TunnelStop(id, tunnelID string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.tunMu.Lock()
	tu := t.tunnels[tunnelID]
	delete(t.tunnels, tunnelID)
	t.tunMu.Unlock()
	if tu == nil {
		return errors.New("tunnel không chạy")
	}
	tu.stop()
	return nil
}

// TunnelList lists a tab's running tunnels, by port.
func (m *Manager) TunnelList(id string) ([]TunnelInfo, error) {
	t, err := m.get(id)
	if err != nil {
		return nil, err
	}
	t.tunMu.Lock()
	out := make([]TunnelInfo, 0, len(t.tunnels))
	for _, tu := range t.tunnels {
		out = append(out, tu.info())
	}
	t.tunMu.Unlock()
	slices.SortFunc(out, func(a, b TunnelInfo) int { return a.Port - b.Port })
	return out, nil
}

// stopTunnels ends every tunnel of a closing tab.
func (t *tab) stopTunnels() {
	t.tunMu.Lock()
	all := t.tunnels
	t.tunnels = nil
	t.tunMu.Unlock()
	for _, tu := range all {
		tu.stop()
	}
}

func (t *tab) sshClient() interface {
	Dial(n, addr string) (net.Conn, error)
} {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.client == nil || t.closed {
		return nil
	}
	return t.client
}

func (tu *sshTunnel) info() TunnelInfo {
	tu.mu.Lock()
	defer tu.mu.Unlock()
	return TunnelInfo{
		TunnelSpec: tu.spec, Addr: tu.ln.Addr().String(), Conns: tu.open, Total: tu.total,
		In: tu.in.Load(), Out: tu.out.Load(), Failed: tu.failed, LastError: tu.lastErr, Since: tu.since.UnixMilli(),
	}
}

func (tu *sshTunnel) stop() {
	tu.mu.Lock()
	tu.stopped = true
	conns := tu.conns
	tu.conns = map[net.Conn]struct{}{}
	tu.mu.Unlock()
	tu.ln.Close()
	for c := range conns {
		c.Close()
	}
}

// track adds c to the open connections; false once the tunnel stopped.
func (tu *sshTunnel) track(c net.Conn) bool {
	tu.mu.Lock()
	defer tu.mu.Unlock()
	if tu.stopped {
		return false
	}
	tu.conns[c] = struct{}{}
	return true
}

func (tu *sshTunnel) untrack(c net.Conn) {
	tu.mu.Lock()
	delete(tu.conns, c)
	tu.mu.Unlock()
}

func (tu *sshTunnel) fail(err error) {
	tu.mu.Lock()
	tu.failed++
	tu.lastErr = err.Error()
	tu.mu.Unlock()
}

func (t *tab) tunAccept(tu *sshTunnel) {
	for {
		c, err := tu.ln.Accept()
		if err != nil {
			return // stopped
		}
		if !tu.track(c) {
			c.Close()
			return
		}
		tu.mu.Lock()
		tu.total++
		tu.open++
		tu.mu.Unlock()
		go func() {
			defer func() {
				tu.mu.Lock()
				tu.open--
				tu.mu.Unlock()
			}()
			defer tu.untrack(c)
			defer c.Close()
			if err := t.tunServe(tu, c); err != nil {
				tu.fail(err)
			}
		}()
	}
}

func (t *tab) tunServe(tu *sshTunnel, c net.Conn) error {
	cl := t.sshClient()
	if cl == nil {
		return errors.New("tab đang mất kết nối tới server")
	}
	var target string
	var socks *socksReq
	if tu.spec.Kind == TunnelLocal {
		target = net.JoinHostPort(tu.spec.Host, strconv.Itoa(tu.spec.HostPort))
	} else {
		c.SetDeadline(time.Now().Add(15 * time.Second))
		r, err := socksHandshake(c)
		if err != nil {
			return err
		}
		socks, target = r, r.target
	}
	rc, err := cl.Dial("tcp", target)
	if err != nil {
		if socks != nil {
			socks.reply(c, false)
		}
		msg := err.Error()
		if strings.Contains(msg, "prohibited") {
			msg += " (server tắt AllowTcpForwarding trong sshd_config)"
		}
		return fmt.Errorf("server không mở được kết nối tới %s: %s", target, msg)
	}
	defer rc.Close()
	if socks != nil {
		if err := socks.reply(c, true); err != nil {
			return nil
		}
		c.SetDeadline(time.Time{})
	}
	if !tu.track(rc) { // stopping closes both ends
		return nil
	}
	defer tu.untrack(rc)
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn, n *atomic.Int64) {
		// A reset or failed write ends both ways; an end of input only
		// this one, as TCP does.
		if err := copyCount(dst, src, n); err != nil {
			c.Close()
			rc.Close()
		} else {
			closeWrite(dst)
		}
		done <- struct{}{}
	}
	go pipe(rc, c, &tu.out)
	go pipe(c, rc, &tu.in)
	<-done
	<-done
	return nil
}

func copyCount(dst io.Writer, src io.Reader, n *atomic.Int64) error {
	buf := make([]byte, 32<<10)
	for {
		k, err := src.Read(buf)
		if k > 0 {
			if _, werr := dst.Write(buf[:k]); werr != nil {
				return werr
			}
			n.Add(int64(k))
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		cw.CloseWrite()
	} else {
		c.Close()
	}
}

// socksReq is a SOCKS CONNECT request.
type socksReq struct {
	v4     bool
	target string
}

// socksHandshake reads a SOCKS5 (no authentication) or SOCKS4/4a CONNECT
// request. Names are resolved by the server, as with ssh -D.
func socksHandshake(c net.Conn) (*socksReq, error) {
	var b [262]byte
	if _, err := io.ReadFull(c, b[:1]); err != nil {
		return nil, err
	}
	switch b[0] {
	case 4:
		return socks4(c)
	case 5:
	default:
		return nil, fmt.Errorf("không phải SOCKS (byte đầu %#x)", b[0])
	}
	if _, err := io.ReadFull(c, b[:1]); err != nil {
		return nil, err
	}
	methods := b[1 : 1+int(b[0])]
	if _, err := io.ReadFull(c, methods); err != nil {
		return nil, err
	}
	if !slices.Contains(methods, 0) {
		c.Write([]byte{5, 0xff})
		return nil, errors.New("chương trình đòi SOCKS có mật khẩu; tunnel này không dùng mật khẩu")
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return nil, err
	}
	if _, err := io.ReadFull(c, b[:4]); err != nil {
		return nil, err
	}
	if b[0] != 5 {
		return nil, errors.New("yêu cầu SOCKS hỏng")
	}
	if b[1] != 1 {
		c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return nil, fmt.Errorf("SOCKS chỉ hỗ trợ CONNECT (chương trình xin lệnh %d)", b[1])
	}
	var host string
	switch b[3] {
	case 1:
		if _, err := io.ReadFull(c, b[:4]); err != nil {
			return nil, err
		}
		host = net.IP(b[:4]).String()
	case 4:
		if _, err := io.ReadFull(c, b[:16]); err != nil {
			return nil, err
		}
		host = net.IP(b[:16]).String()
	case 3:
		if _, err := io.ReadFull(c, b[:1]); err != nil {
			return nil, err
		}
		n := int(b[0])
		if _, err := io.ReadFull(c, b[:n]); err != nil {
			return nil, err
		}
		host = string(b[:n])
	default:
		c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return nil, errors.New("SOCKS: kiểu địa chỉ không rõ")
	}
	if _, err := io.ReadFull(c, b[:2]); err != nil {
		return nil, err
	}
	port := binary.BigEndian.Uint16(b[:2])
	return &socksReq{target: net.JoinHostPort(host, strconv.Itoa(int(port)))}, nil
}

func socks4(c net.Conn) (*socksReq, error) {
	var b [7]byte
	if _, err := io.ReadFull(c, b[:]); err != nil {
		return nil, err
	}
	if b[0] != 1 {
		c.Write([]byte{0, 0x5b, 0, 0, 0, 0, 0, 0})
		return nil, errors.New("SOCKS4 chỉ hỗ trợ CONNECT")
	}
	port := binary.BigEndian.Uint16(b[1:3])
	ip := net.IP(b[3:7])
	if _, err := readZ(c); err != nil { // user id
		return nil, err
	}
	host := ip.String()
	if ip[0] == 0 && ip[1] == 0 && ip[2] == 0 && ip[3] != 0 { // 4a: a name follows
		name, err := readZ(c)
		if err != nil {
			return nil, err
		}
		host = name
	}
	return &socksReq{v4: true, target: net.JoinHostPort(host, strconv.Itoa(int(port)))}, nil
}

// readZ reads a NUL-terminated string of at most 255 bytes.
func readZ(c net.Conn) (string, error) {
	var s []byte
	var b [1]byte
	for {
		if _, err := io.ReadFull(c, b[:]); err != nil {
			return "", err
		}
		if b[0] == 0 {
			return string(s), nil
		}
		if len(s) == 255 {
			return "", errors.New("SOCKS4: tên quá dài")
		}
		s = append(s, b[0])
	}
}

func (r *socksReq) reply(c net.Conn, ok bool) error {
	var err error
	switch {
	case r.v4 && ok:
		_, err = c.Write([]byte{0, 0x5a, 0, 0, 0, 0, 0, 0})
	case r.v4:
		_, err = c.Write([]byte{0, 0x5b, 0, 0, 0, 0, 0, 0})
	case ok:
		_, err = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	default:
		_, err = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
	}
	return err
}
