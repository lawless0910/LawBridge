package proxy

import (
	"fmt"
	"io"
	"net"
	"testing"
	"time"
)

func TestLimiterBudget(t *testing.T) {
	clock := time.Unix(1000, 0)
	var slept []time.Duration
	l := newLimiter(1000)
	l.now = func() time.Time { return clock }
	l.last = clock
	l.sleep = func(d time.Duration) { slept = append(slept, d); clock = clock.Add(d) }

	l.take(600) // within the one second of burst
	l.take(400)
	if len(slept) != 0 {
		t.Fatalf("slept %v within the burst", slept)
	}
	l.take(500) // 500 bytes over: half a second
	clock = clock.Add(2 * time.Second)
	l.take(1500) // the budget refilled to 1000 at most: 500 over again
	if fmt.Sprint(slept) != "[500ms 500ms]" {
		t.Fatalf("slept %v", slept)
	}
	var none *limiter
	none.take(1 << 20) // no limit
}

// startSource is an upstream that sends n bytes and closes.
func startSource(t *testing.T, n int) string {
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
				io.CopyN(c, zeros{}, int64(n))
			}()
		}
	}()
	return ln.Addr().String()
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

func TestRateLimit(t *testing.T) {
	const rate, size = 200_000, 500_000 // bytes/s; 1s of burst, then 1.5s
	h := newHarness(t, startSource(t, size), func(c *Config) { c.RateLimit = rate })
	t0 := time.Now()
	c, br, resp := h.send("CONNECT allowed.test:443 HTTP/1.1\r\nHost: allowed.test:443\r\n" + authHeader(testToken) + "\r\n")
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	c.SetDeadline(time.Now().Add(20 * time.Second))
	n, err := io.Copy(io.Discard, br)
	took := time.Since(t0)
	if err != nil || n != size {
		t.Fatalf("got %d bytes, %v", n, err)
	}
	if took < 1400*time.Millisecond || took > 4*time.Second {
		t.Errorf("%d bytes at %d B/s took %v, want about 1.5s", size, rate, took)
	}
}
