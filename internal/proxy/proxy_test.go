package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lawless0910/LawBridge/internal/audit"
	"github.com/lawless0910/LawBridge/internal/proxy/policy"
)

const testToken = "abcdefghijABCDEFGHIJ0123456789xy"

// publicIP is what the fake resolver returns for allowed names; the fake
// dialer maps it to a local test server, because 127.0.0.1 itself is blocked.
var publicIP = netip.MustParseAddr("93.184.216.34")

type fakeResolver struct {
	mu    sync.Mutex
	addrs map[string][]netip.Addr
	calls map[string]int
}

func (r *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls[host]++
	a, ok := r.addrs[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	return a, nil
}

type harness struct {
	t        *testing.T
	srv      *Server
	addr     string
	resolver *fakeResolver
	events   chan audit.Event
	dialed   chan string
	abuse    atomic.Int32
}

// newHarness starts a proxy whose upstream for publicIP:<port> is target
// (a "host:port" on loopback).
func newHarness(t *testing.T, target string, tweak func(*Config)) *harness {
	t.Helper()
	pol, err := policy.New([]policy.Rule{
		{Pattern: "allowed.test", Ports: []int{443, 80}},
		{Pattern: "rebind.test"},
		{Pattern: "multi.test"},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		t:      t,
		events: make(chan audit.Event, 100),
		dialed: make(chan string, 100),
		resolver: &fakeResolver{
			calls: map[string]int{},
			addrs: map[string][]netip.Addr{
				// Go's resolver can return A records IPv4-mapped; make sure that works.
				"allowed.test": {netip.AddrFrom16(publicIP.As16())},
				"rebind.test":  {netip.MustParseAddr("10.0.0.1")},
				"multi.test":   {publicIP, netip.MustParseAddr("127.0.0.1")},
			},
		},
	}
	cfg := Config{
		Policy:   pol,
		Token:    testToken,
		Resolver: h.resolver,
		Audit:    audit.SinkFunc(func(e audit.Event) { h.events <- e }),
		Dial: func(ctx context.Context, network, addr string) (net.Conn, error) {
			h.dialed <- addr
			if !strings.HasPrefix(addr, publicIP.String()+":") {
				return nil, fmt.Errorf("test dialer: unexpected address %s", addr)
			}
			var d net.Dialer
			return d.DialContext(ctx, network, target)
		},
		OnAuthAbuse: func() { h.abuse.Add(1) },
	}
	if tweak != nil {
		tweak(&cfg)
	}
	srv, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() {
		ln.Close()
		srv.Close()
	})
	h.srv, h.addr = srv, ln.Addr().String()
	return h
}

func authHeader(token string) string {
	return "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(AuthUser+":"+token)) + "\r\n"
}

// send writes a raw request and returns the conn, a reader on it and the
// parsed response head.
func (h *harness) send(raw string) (net.Conn, *bufio.Reader, *http.Response) {
	h.t.Helper()
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, raw); err != nil {
		h.t.Fatal(err)
	}
	br := bufio.NewReader(c)
	method := strings.SplitN(raw, " ", 2)[0]
	resp, err := http.ReadResponse(br, &http.Request{Method: method})
	if err != nil {
		h.t.Fatalf("reading response: %v", err)
	}
	return c, br, resp
}

func (h *harness) event() audit.Event {
	h.t.Helper()
	select {
	case e := <-h.events:
		return e
	case <-time.After(5 * time.Second):
		h.t.Fatal("no audit event")
		return audit.Event{}
	}
}

func startEcho(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				io.Copy(c, c)
			}()
		}
	}()
	return ln.Addr().String()
}

func TestConnectTunnel(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	c, br, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\nHost: allowed.test:443\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if _, err := io.WriteString(c, "hello"); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	c.(*net.TCPConn).CloseWrite()
	io.Copy(io.Discard, br)

	if got := <-h.dialed; got != "93.184.216.34:443" {
		t.Errorf("dialed %s, want the checked IP", got)
	}
	e := h.event()
	if e.Event != audit.Request || e.Target != "allowed.test:443" || e.ResolvedIP != "93.184.216.34" ||
		e.BytesUp != 5 || e.BytesDown != 5 || e.Method != "CONNECT" {
		t.Errorf("audit event = %+v", e)
	}
	if n := h.resolver.calls["allowed.test"]; n != 1 {
		t.Errorf("resolved %d times, want exactly 1 (no re-resolve)", n)
	}
}

func TestConnectForwardsEarlyData(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	// The client sends tunnel bytes in the same write as the request.
	c, br, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\nEARLY")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	buf := make([]byte, 5)
	if _, err := io.ReadFull(br, buf); err != nil || string(buf) != "EARLY" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	c.Close()
}

func TestDenials(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	tests := []struct {
		name, req, reason string
		status            int
	}{
		{"not allowlisted", "CONNECT example.com:443 HTTP/1.1\r\n", "not_allowlisted", 403},
		{"port 22", "CONNECT allowed.test:22 HTTP/1.1\r\n", "port", 403},
		{"ip literal", "CONNECT 93.184.216.34:443 HTTP/1.1\r\n", "ip_literal", 403},
		{"dns to private ip", "CONNECT rebind.test:443 HTTP/1.1\r\n", "blocked_ip", 403},
		{"one of several ips private", "CONNECT multi.test:443 HTTP/1.1\r\n", "blocked_ip", 403},
		{"POST", "POST http://allowed.test/ HTTP/1.1\r\nContent-Length: 0\r\n", "method_not_allowed", 405},
		{"https absolute GET", "GET https://allowed.test/ HTTP/1.1\r\n", "method_not_allowed", 405},
		{"origin-form GET", "GET / HTTP/1.1\r\nHost: allowed.test\r\n", "method_not_allowed", 405},
		{"bad CONNECT target", "CONNECT allowed.test HTTP/1.1\r\n", "bad_target", 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h.t = t
			_, _, resp := h.send(tt.req + authHeader(testToken) + "\r\n")
			if resp.StatusCode != tt.status {
				t.Errorf("status %d, want %d", resp.StatusCode, tt.status)
			}
			e := h.event()
			if e.Event != audit.Deny || e.Reason != tt.reason {
				t.Errorf("audit = %+v, want deny/%s", e, tt.reason)
			}
		})
	}
	select {
	case a := <-h.dialed:
		t.Errorf("denied request dialed %s", a)
	default:
	}
}

func TestDNSFailure(t *testing.T) {
	pol, _ := policy.New([]policy.Rule{{Pattern: "nxdomain.test"}}, nil)
	h := newHarness(t, startEcho(t), func(c *Config) { c.Policy = pol })
	_, _, resp := h.send("CONNECT nxdomain.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 502 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if e := h.event(); !strings.HasPrefix(e.Reason, "dns_error") {
		t.Errorf("audit = %+v", e)
	}
}

func TestAuth(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	for _, hdr := range []string{
		"",
		authHeader("wrong-token-wrong-token-wrong-to"),
		"Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("root:"+testToken)) + "\r\n",
		"Proxy-Authorization: Bearer " + testToken + "\r\n",
		"Proxy-Authorization: Basic !!!notbase64\r\n",
	} {
		_, _, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + hdr + "\r\n")
		if resp.StatusCode != 407 {
			t.Errorf("header %q: status %d, want 407", hdr, resp.StatusCode)
		}
		if !strings.HasPrefix(resp.Header.Get("Proxy-Authenticate"), "Basic") {
			t.Errorf("missing Proxy-Authenticate")
		}
		if e := h.event(); e.Event != audit.AuthFail {
			t.Errorf("audit = %+v", e)
		}
	}
}

func TestAuthAbuseClosesSession(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	bad := "CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader("x-wrong-wrong-wrong-wrong-wrong-x") + "\r\n"
	good := "CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n"

	// 9 failures, a success, 9 more failures: never 10 in a row.
	for i := 0; i < 9; i++ {
		h.send(bad)
	}
	c, _, _ := h.send(good)
	c.Close()
	for i := 0; i < 9; i++ {
		h.send(bad)
	}
	time.Sleep(100 * time.Millisecond)
	if n := h.abuse.Load(); n != 0 {
		t.Fatalf("OnAuthAbuse called %d times before 10 consecutive failures", n)
	}
	h.send(bad)
	h.send(bad) // the callback fires once only
	deadline := time.Now().Add(2 * time.Second)
	for h.abuse.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
	if n := h.abuse.Load(); n != 1 {
		t.Fatalf("OnAuthAbuse called %d times, want 1", n)
	}
}

func TestHTTPForward(t *testing.T) {
	var got *http.Request
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(context.Background())
		w.Header().Set("X-Up", "1")
		io.WriteString(w, "repo-data")
	}))
	defer up.Close()
	h := newHarness(t, strings.TrimPrefix(up.URL, "http://"), nil)

	_, br, resp := h.send("GET http://allowed.test/dists/noble/InRelease HTTP/1.1\r\nHost: allowed.test\r\n" +
		"User-Agent: Debian APT-HTTP/1.3\r\nProxy-Connection: keep-alive\r\n" + authHeader(testToken) + "\r\n")
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	_ = br
	if resp.StatusCode != 200 || string(body) != "repo-data" {
		t.Fatalf("status %d body %q", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Up") != "1" {
		t.Errorf("response headers: %v", resp.Header)
	}
	if got.RequestURI != "/dists/noble/InRelease" {
		t.Errorf("upstream RequestURI %q, want origin-form", got.RequestURI)
	}
	if got.Header.Get("Proxy-Authorization") != "" || got.Header.Get("Proxy-Connection") != "" {
		t.Errorf("proxy headers leaked upstream: %v", got.Header)
	}
	if got.UserAgent() != "Debian APT-HTTP/1.3" {
		t.Errorf("user agent %q", got.UserAgent())
	}
	if d := <-h.dialed; d != "93.184.216.34:80" {
		t.Errorf("dialed %s", d)
	}
	e := h.event()
	if e.Event != audit.Request || e.Method != "GET" || e.BytesDown == 0 || e.BytesUp == 0 ||
		e.Target != "http://allowed.test/dists/noble/InRelease" {
		t.Errorf("audit = %+v", e)
	}
}

func TestRemoveHopHeaders(t *testing.T) {
	h := http.Header{
		"Connection":          {"X-Secret, keep-alive"},
		"X-Secret":            {"hop"},
		"Keep-Alive":          {"timeout=5"},
		"Proxy-Authorization": {"Basic x"},
		"Proxy-Connection":    {"keep-alive"},
		"Upgrade":             {"h2c"},
		"X-Keep":              {"1"},
	}
	removeHopHeaders(h)
	if len(h) != 1 || h.Get("X-Keep") != "1" {
		t.Fatalf("after filtering: %v", h)
	}
}

func TestHTTPHead(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1234")
	}))
	defer up.Close()
	h := newHarness(t, strings.TrimPrefix(up.URL, "http://"), nil)
	_, _, resp := h.send("HEAD http://allowed.test/x HTTP/1.1\r\nHost: allowed.test\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 200 || resp.ContentLength != 1234 {
		t.Fatalf("status %d, content-length %d", resp.StatusCode, resp.ContentLength)
	}
}

func TestMaxConns(t *testing.T) {
	h := newHarness(t, startEcho(t), func(c *Config) { c.MaxConns = 1 })
	c1, _, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 200 {
		t.Fatalf("first: %d", resp.StatusCode)
	}
	_, _, resp = h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 503 {
		t.Fatalf("second: %d, want 503", resp.StatusCode)
	}
	c1.Close()
	// The slot frees up once the first tunnel ends.
	deadline := time.Now().Add(3 * time.Second)
	for {
		_, _, resp = h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
		if resp.StatusCode == 200 || time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("after release: %d", resp.StatusCode)
	}
}

func TestOversizedHeader(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	c, err := net.Dial("tcp", h.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))
	go io.WriteString(c, "CONNECT allowed.test:443 HTTP/1.1\r\nX-Pad: "+strings.Repeat("a", 100<<10)+"\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatalf("expected a 400 response, got %v", err)
	}
	if resp.StatusCode != 400 {
		t.Fatalf("status %d", resp.StatusCode)
	}
}

func TestIdleTimeoutClosesTunnel(t *testing.T) {
	h := newHarness(t, startEcho(t), func(c *Config) { c.IdleTimeout = 200 * time.Millisecond })
	_, br, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	start := time.Now()
	_, err := br.ReadByte() // nothing is sent; the proxy must close the tunnel
	if err == nil {
		t.Fatal("expected tunnel to close")
	}
	if el := time.Since(start); el > 5*time.Second {
		t.Fatalf("tunnel closed after %v; idle timeout not applied", el)
	}
}

func TestLastActivityAdvances(t *testing.T) {
	h := newHarness(t, startEcho(t), nil)
	before := h.srv.LastActivity()
	time.Sleep(20 * time.Millisecond)
	c, _, _ := h.send("CONNECT allowed.test:443 HTTP/1.1\r\n" + authHeader(testToken) + "\r\n")
	c.Close()
	if !h.srv.LastActivity().After(before) {
		t.Fatal("LastActivity did not advance")
	}
}

func TestNewValidates(t *testing.T) {
	pol, _ := policy.New(nil, nil)
	if _, err := New(Config{Token: testToken}); err == nil {
		t.Error("missing policy accepted")
	}
	if _, err := New(Config{Policy: pol, Token: "short"}); err == nil {
		t.Error("short token accepted")
	}
}
