package proxy

import (
	"sync"
	"time"
)

// limiter shares a bandwidth budget between the connections of a session:
// a token bucket holding at most one second's worth of bytes. Callers that
// overdraw it sleep until the budget has caught up, which slows the TCP
// connection behind them.
type limiter struct {
	rate float64 // bytes per second

	mu    sync.Mutex
	avail float64 // bytes; below zero, the time to wait for
	last  time.Time

	sleep func(time.Duration) // tests
	now   func() time.Time
}

func newLimiter(bytesPerSecond float64) *limiter {
	l := &limiter{rate: bytesPerSecond, sleep: time.Sleep, now: time.Now}
	l.avail, l.last = bytesPerSecond, l.now()
	return l
}

// take accounts for n bytes moved and waits while the budget is overdrawn.
// A nil limiter does nothing.
func (l *limiter) take(n int) {
	if l == nil || n <= 0 {
		return
	}
	l.mu.Lock()
	now := l.now()
	l.avail = min(l.rate, l.avail+now.Sub(l.last).Seconds()*l.rate)
	l.last = now
	l.avail -= float64(n)
	var wait time.Duration
	if l.avail < 0 {
		wait = time.Duration(-l.avail / l.rate * float64(time.Second))
	}
	l.mu.Unlock()
	if wait > 0 {
		l.sleep(wait)
	}
}
