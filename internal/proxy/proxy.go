// Package proxy implements the laptop-side HTTP proxy engine (spec section 7.4).
//
// It serves connections that arrive over the SSH remote forward. Supported:
//   - CONNECT host:port — byte-for-byte tunnel, never TLS MITM;
//   - GET/HEAD with an absolute http:// URL — forwarded (for plain-http,
//     GPG-signed apt/yum repos).
//
// Every request needs Proxy-Authorization: Basic base64("lawbridge:<token>").
// Each client connection carries exactly one request and is then closed, which
// keeps the code small and every request individually audited.
package proxy

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
)

// AuthUser is the fixed proxy username; the per-session token is the password.
const AuthUser = "lawbridge"

// Defaults from the spec.
const (
	DefaultMaxConns        = 256
	DefaultDialTimeout     = 15 * time.Second
	DefaultIdleTimeout     = 5 * time.Minute
	DefaultHeaderTimeout   = 30 * time.Second
	DefaultMaxAuthFailures = 10

	maxHeaderBytes = 64 << 10
	// After one direction of a tunnel ends, the other gets this long to finish.
	drainTimeout = 10 * time.Second
	minTokenLen  = 16
)

// Resolver looks up a hostname. *net.Resolver satisfies it.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// DialFunc opens an upstream connection to an "ip:port" address.
type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Config configures a Server. Policy and Token are required.
type Config struct {
	Policy *policy.Policy
	Token  string

	Resolver Resolver   // default net.DefaultResolver
	Dial     DialFunc   // default net.Dialer.DialContext
	Audit    audit.Sink // default audit.Discard

	MaxConns        int
	DialTimeout     time.Duration
	IdleTimeout     time.Duration
	HeaderTimeout   time.Duration
	MaxAuthFailures int
	// OnAuthAbuse is called once, in its own goroutine, after MaxAuthFailures
	// consecutive failed authentications. The session should end.
	OnAuthAbuse func()
	// RateLimit caps the bytes per second that all of the session's
	// connections move together, both ways (spec 7.4); 0 = no limit.
	RateLimit float64
}

// Server is the proxy engine for one session.
type Server struct {
	cfg   Config
	token []byte
	sem   chan struct{}
	limit *limiter // nil: no limit

	authFails    atomic.Int32
	abuseOnce    sync.Once
	lastActivity atomic.Int64 // unix nanos

	mu     sync.Mutex
	conns  map[net.Conn]struct{}
	closed bool
	wg     sync.WaitGroup
}

// New validates cfg, fills defaults and returns a Server.
func New(cfg Config) (*Server, error) {
	if cfg.Policy == nil {
		return nil, errors.New("proxy: Policy is required")
	}
	if len(cfg.Token) < minTokenLen {
		return nil, fmt.Errorf("proxy: token must be at least %d bytes", minTokenLen)
	}
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if cfg.Dial == nil {
		cfg.Dial = (&net.Dialer{}).DialContext
	}
	if cfg.Audit == nil {
		cfg.Audit = audit.Discard
	}
	if cfg.MaxConns <= 0 {
		cfg.MaxConns = DefaultMaxConns
	}
	if cfg.DialTimeout <= 0 {
		cfg.DialTimeout = DefaultDialTimeout
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = DefaultIdleTimeout
	}
	if cfg.HeaderTimeout <= 0 {
		cfg.HeaderTimeout = DefaultHeaderTimeout
	}
	if cfg.MaxAuthFailures <= 0 {
		cfg.MaxAuthFailures = DefaultMaxAuthFailures
	}
	s := &Server{
		cfg:   cfg,
		token: []byte(cfg.Token),
		sem:   make(chan struct{}, cfg.MaxConns),
		conns: make(map[net.Conn]struct{}),
	}
	if cfg.RateLimit > 0 {
		s.limit = newLimiter(cfg.RateLimit)
	}
	s.touch()
	return s, nil
}

// LastActivity is when the proxy last accepted a request or moved data.
// The session uses it for the idle timeout.
func (s *Server) LastActivity() time.Time {
	return time.Unix(0, s.lastActivity.Load())
}

func (s *Server) touch() { s.lastActivity.Store(time.Now().UnixNano()) }

// Serve accepts connections from ln until Accept fails (for example because
// ln was closed) and returns that error.
func (s *Server) Serve(ln net.Listener) error {
	for {
		c, err := ln.Accept()
		if err != nil {
			return err
		}
		s.ServeConn(c)
	}
}

// ServeConn handles one client connection in a new goroutine.
func (s *Server) ServeConn(c net.Conn) {
	select {
	case s.sem <- struct{}{}:
	default:
		s.cfg.Audit.Log(audit.Event{Event: audit.Deny, Reason: "too_many_connections"})
		go func() {
			_ = c.SetWriteDeadline(time.Now().Add(5 * time.Second))
			writeStatus(c, http.StatusServiceUnavailable, "too many connections", nil)
			lingerClose(c)
		}()
		return
	}
	if !s.track(c) {
		<-s.sem
		c.Close()
		return
	}
	s.wg.Go(func() {
		defer func() {
			lingerClose(c)
			s.untrack(c)
			<-s.sem
		}()
		s.handle(c)
	})
}

// Close closes every active client connection and waits for handlers to
// return. It does not close listeners passed to Serve.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	for c := range s.conns {
		c.Close()
	}
	s.mu.Unlock()
	s.wg.Wait()
	return nil
}

func (s *Server) track(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrack(c net.Conn) {
	s.mu.Lock()
	delete(s.conns, c)
	s.mu.Unlock()
}

func (s *Server) handle(raw net.Conn) {
	c := &idleConn{Conn: raw, onActivity: s.touch}
	// Header phase: fixed deadline and size cap.
	_ = raw.SetReadDeadline(time.Now().Add(s.cfg.HeaderTimeout))
	lr := &io.LimitedReader{R: c, N: maxHeaderBytes}
	br := bufio.NewReader(lr)
	req, err := http.ReadRequest(br)
	if err != nil {
		if !errors.Is(err, io.EOF) {
			writeStatus(c, http.StatusBadRequest, "bad request", nil)
		}
		return
	}
	_ = raw.SetReadDeadline(time.Time{})
	lr.N = math.MaxInt64
	c.setTimeout(s.cfg.IdleTimeout)
	s.touch()

	start := time.Now()
	ev := audit.Event{Method: req.Method, Target: requestTarget(req)}

	if !s.authorized(req) {
		ev.Event, ev.Reason = audit.AuthFail, "bad_or_missing_credentials"
		s.cfg.Audit.Log(ev)
		writeStatus(c, http.StatusProxyAuthRequired, "proxy authentication required",
			http.Header{"Proxy-Authenticate": {`Basic realm="lawbridge"`}})
		s.authFailed()
		return
	}
	s.authFails.Store(0)

	switch {
	case req.Method == http.MethodConnect:
		s.handleConnect(c, br, req, ev, start)
	case (req.Method == http.MethodGet || req.Method == http.MethodHead) && req.URL.IsAbs() && req.URL.Scheme == "http":
		s.handleHTTP(c, req, ev, start)
	default:
		ev.Event, ev.Reason = audit.Deny, "method_not_allowed"
		s.cfg.Audit.Log(ev)
		writeStatus(c, http.StatusMethodNotAllowed, "only CONNECT, and GET/HEAD with an absolute http:// URL, are allowed", nil)
	}
}

func requestTarget(req *http.Request) string {
	if req.Method == http.MethodConnect {
		return req.Host
	}
	if req.URL != nil && req.URL.IsAbs() {
		return req.URL.Scheme + "://" + req.URL.Host + req.URL.Path
	}
	return req.RequestURI
}

func (s *Server) authorized(req *http.Request) bool {
	h := req.Header.Get("Proxy-Authorization")
	const prefix = "Basic "
	if len(h) < len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	dec, err := base64.StdEncoding.DecodeString(strings.TrimSpace(h[len(prefix):]))
	if err != nil {
		return false
	}
	user, pass, ok := strings.Cut(string(dec), ":")
	userOK := subtle.ConstantTimeCompare([]byte(user), []byte(AuthUser))
	passOK := subtle.ConstantTimeCompare([]byte(pass), s.token)
	return ok && userOK&passOK == 1
}

func (s *Server) authFailed() {
	if int(s.authFails.Add(1)) >= s.cfg.MaxAuthFailures && s.cfg.OnAuthAbuse != nil {
		s.abuseOnce.Do(func() { go s.cfg.OnAuthAbuse() })
	}
}

// upstreamError carries the HTTP status to return for a failed dial.
type upstreamError struct {
	status int
	reason string
	err    error
}

func (e *upstreamError) Error() string { return e.reason + ": " + e.err.Error() }

// dialTarget runs the policy checks and dials exactly the IP that passed them.
func (s *Server) dialTarget(ctx context.Context, host string, port int) (net.Conn, netip.Addr, error) {
	literal, err := s.cfg.Policy.CheckTarget(host, port)
	if err != nil {
		return nil, netip.Addr{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.DialTimeout)
	defer cancel()

	var ips []netip.Addr
	if literal.IsValid() {
		ips = []netip.Addr{literal}
	} else {
		ips, err = s.cfg.Resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, netip.Addr{}, &upstreamError{http.StatusBadGateway, "dns_error", err}
		}
		if len(ips) == 0 {
			return nil, netip.Addr{}, &upstreamError{http.StatusBadGateway, "dns_error", errors.New("no addresses")}
		}
	}
	// Every resolved address must pass, not just the one we end up using:
	// a name that resolves to an internal IP at all is treated as hostile.
	for i, ip := range ips {
		// The Go resolver may return A records as IPv4-mapped IPv6.
		ips[i] = ip.Unmap()
		if err := s.cfg.Policy.CheckIP(ips[i]); err != nil {
			return nil, netip.Addr{}, err
		}
	}
	var lastErr error
	for _, ip := range ips {
		conn, err := s.cfg.Dial(ctx, "tcp", netip.AddrPortFrom(ip, uint16(port)).String())
		if err == nil {
			return conn, ip, nil
		}
		lastErr = err
	}
	status := http.StatusBadGateway
	var ne net.Error
	if errors.As(lastErr, &ne) && ne.Timeout() || errors.Is(lastErr, context.DeadlineExceeded) {
		status = http.StatusGatewayTimeout
	}
	return nil, netip.Addr{}, &upstreamError{status, "dial_error", lastErr}
}

// refuse writes the error response for a failed dialTarget and audits it.
func (s *Server) refuse(c net.Conn, ev audit.Event, start time.Time, err error) {
	ev.DurationMS = time.Since(start).Milliseconds()
	var d *policy.Denial
	var ue *upstreamError
	switch {
	case errors.As(err, &d):
		ev.Event, ev.Reason = audit.Deny, d.Reason
		s.cfg.Audit.Log(ev)
		writeStatus(c, http.StatusForbidden, "denied by lawbridge policy: "+d.Reason, nil)
	case errors.As(err, &ue):
		ev.Event, ev.Reason = audit.Request, ue.Error()
		s.cfg.Audit.Log(ev)
		writeStatus(c, ue.status, ue.reason, nil)
	default:
		ev.Event, ev.Reason = audit.Request, err.Error()
		s.cfg.Audit.Log(ev)
		writeStatus(c, http.StatusBadGateway, "upstream error", nil)
	}
}

func (s *Server) handleConnect(c *idleConn, br *bufio.Reader, req *http.Request, ev audit.Event, start time.Time) {
	host, portStr, err := net.SplitHostPort(req.Host)
	port, perr := strconv.Atoi(portStr)
	if err != nil || perr != nil {
		ev.Event, ev.Reason = audit.Deny, "bad_target"
		s.cfg.Audit.Log(ev)
		writeStatus(c, http.StatusBadRequest, "CONNECT target must be host:port", nil)
		return
	}
	rawUp, ip, err := s.dialTarget(context.Background(), host, port)
	if err != nil {
		s.refuse(c, ev, start, err)
		return
	}
	up := &idleConn{Conn: rawUp, onActivity: s.touch, limit: s.limit}
	up.setTimeout(s.cfg.IdleTimeout)
	defer up.Close()
	ev.ResolvedIP = ip.String()

	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	// br may already hold bytes the client sent right after the request
	// (e.g. a TLS ClientHello); copying from br forwards them first.
	ev.BytesUp, ev.BytesDown = pipe(c, br, up)
	ev.Event = audit.Request
	ev.DurationMS = time.Since(start).Milliseconds()
	s.cfg.Audit.Log(ev)
}

// pipe copies client→upstream and upstream→client until both directions end.
func pipe(client *idleConn, clientR io.Reader, up *idleConn) (upBytes, downBytes int64) {
	var once sync.Once
	drain := func() {
		once.Do(func() {
			client.setTimeout(drainTimeout)
			up.setTimeout(drainTimeout)
			deadline := time.Now().Add(drainTimeout)
			_ = client.SetDeadline(deadline)
			_ = up.SetDeadline(deadline)
		})
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		upBytes, _ = io.Copy(up, clientR)
		up.closeWrite()
		drain()
	})
	downBytes, _ = io.Copy(client, up)
	client.closeWrite()
	drain()
	wg.Wait()
	return upBytes, downBytes
}

func (s *Server) handleHTTP(c *idleConn, req *http.Request, ev audit.Event, start time.Time) {
	host := req.URL.Hostname()
	port := policy.PortHTTP
	if p := req.URL.Port(); p != "" {
		var err error
		if port, err = strconv.Atoi(p); err != nil {
			ev.Event, ev.Reason = audit.Deny, "bad_target"
			s.cfg.Audit.Log(ev)
			writeStatus(c, http.StatusBadRequest, "bad port", nil)
			return
		}
	}
	rawUp, ip, err := s.dialTarget(req.Context(), host, port)
	if err != nil {
		s.refuse(c, ev, start, err)
		return
	}
	up := &idleConn{Conn: rawUp, onActivity: s.touch, limit: s.limit}
	up.setTimeout(s.cfg.IdleTimeout)
	defer up.Close()
	ev.ResolvedIP = ip.String()

	removeHopHeaders(req.Header)
	req.Header.Del("Proxy-Authorization")
	req.Close = true // one request per upstream connection
	if _, ok := req.Header["User-Agent"]; !ok {
		req.Header["User-Agent"] = []string{""} // stop req.Write adding Go's default
	}
	upW := &countingWriter{w: up}
	if err := req.Write(upW); err != nil {
		s.refuse(c, ev, start, &upstreamError{http.StatusBadGateway, "upstream_write", err})
		return
	}
	resp, err := http.ReadResponse(bufio.NewReader(up), req)
	if err != nil {
		s.refuse(c, ev, start, &upstreamError{http.StatusBadGateway, "upstream_read", err})
		return
	}
	defer resp.Body.Close()
	removeHopHeaders(resp.Header)
	resp.Close = true
	downW := &countingWriter{w: c}
	err = resp.Write(downW)

	ev.Event = audit.Request
	ev.BytesUp, ev.BytesDown = upW.n, downW.n
	ev.DurationMS = time.Since(start).Milliseconds()
	if err != nil {
		ev.Reason = "client_write: " + err.Error()
	}
	s.cfg.Audit.Log(ev)
}

// hopHeaders are connection-scoped and must not be forwarded (RFC 9110 7.6.1).
var hopHeaders = []string{
	"Connection", "Proxy-Connection", "Keep-Alive", "Proxy-Authenticate",
	"Proxy-Authorization", "Te", "Trailer", "Upgrade",
}

func removeHopHeaders(h http.Header) {
	for _, f := range h.Values("Connection") {
		for name := range strings.SplitSeq(f, ",") {
			if name = strings.TrimSpace(name); name != "" {
				h.Del(name)
			}
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
}

// lingerTimeout bounds how long lingerClose waits for the peer.
const lingerTimeout = time.Second

// lingerClose half-closes c and discards what the peer still sends for a
// moment before closing. Closing a socket with unread input makes the OS send
// RST, which can destroy an error response the client has not read yet.
func lingerClose(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
		_ = c.SetReadDeadline(time.Now().Add(lingerTimeout))
		_, _ = io.Copy(io.Discard, io.LimitReader(c, maxHeaderBytes))
	}
	c.Close()
}

func writeStatus(w io.Writer, code int, msg string, extra http.Header) {
	body := "lawbridge: " + msg + "\n"
	var b strings.Builder
	fmt.Fprintf(&b, "HTTP/1.1 %d %s\r\n", code, http.StatusText(code))
	for k, vs := range extra {
		for _, v := range vs {
			fmt.Fprintf(&b, "%s: %s\r\n", k, v)
		}
	}
	fmt.Fprintf(&b, "Content-Type: text/plain; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(body), body)
	_, _ = io.WriteString(w, b.String())
}

// idleConn refreshes its deadline on every Read/Write once a timeout is set,
// so a connection is closed only after a full timeout with no traffic.
type idleConn struct {
	net.Conn
	timeout    atomic.Int64 // nanoseconds; 0 = no refresh
	onActivity func()
	limit      *limiter // upstream connections: the session's bandwidth
}

func (c *idleConn) setTimeout(d time.Duration) { c.timeout.Store(int64(d)) }

func (c *idleConn) refresh() {
	if t := time.Duration(c.timeout.Load()); t > 0 {
		_ = c.Conn.SetDeadline(time.Now().Add(t))
	}
}

func (c *idleConn) Read(b []byte) (int, error) {
	c.refresh()
	n, err := c.Conn.Read(b)
	c.limit.take(n)
	if n > 0 && c.onActivity != nil {
		c.onActivity()
	}
	return n, err
}

func (c *idleConn) Write(b []byte) (int, error) {
	c.limit.take(len(b))
	c.refresh()
	n, err := c.Conn.Write(b)
	if n > 0 && c.onActivity != nil {
		c.onActivity()
	}
	return n, err
}

// closeWrite half-closes when the underlying conn supports it (TCP, SSH
// channels); otherwise it does nothing and the drain timeout ends the pipe.
func (c *idleConn) closeWrite() {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (cw *countingWriter) Write(b []byte) (int, error) {
	n, err := cw.w.Write(b)
	cw.n += int64(n)
	return n, err
}
