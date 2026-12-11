// Package audit writes the laptop-side audit log (spec section 7.6):
// JSON Lines, mode 0600, rotated by size.
package audit

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Event kinds.
const (
	SessionStart = "session_start"
	Request      = "request"
	Deny         = "deny"
	AuthFail     = "auth_fail"
	SessionEnd   = "session_end"
	RevertResult = "revert_result"
)

// Event is one audit log line. Never put the session token in any field.
type Event struct {
	TS         time.Time `json:"ts"`
	Host       string    `json:"host,omitempty"`
	SessionID  string    `json:"session_id,omitempty"`
	Event      string    `json:"event"`
	Method     string    `json:"method,omitempty"`
	Target     string    `json:"target,omitempty"`
	ResolvedIP string    `json:"resolved_ip,omitempty"`
	BytesUp    int64     `json:"bytes_up,omitempty"`
	BytesDown  int64     `json:"bytes_down,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
	Reason     string    `json:"reason,omitempty"`
}

// Sink receives audit events. Implementations must be safe for concurrent use.
type Sink interface {
	Log(Event)
}

// SinkFunc adapts a function to Sink.
type SinkFunc func(Event)

// Log calls f(e).
func (f SinkFunc) Log(e Event) { f(e) }

// Discard drops every event.
var Discard Sink = SinkFunc(func(Event) {})

// Default rotation limits: 50 MB per file, 5 rotated files kept.
const (
	DefaultMaxBytes = 50 << 20
	DefaultMaxFiles = 5
)

// Writer appends events to a JSON Lines file, rotating it to path.1 … path.N
// when it would exceed MaxBytes.
type Writer struct {
	path     string
	maxBytes int64
	maxFiles int

	mu   sync.Mutex
	f    *os.File
	size int64
	// OnError, if set, is called when an event cannot be written. Audit
	// failures must not crash the proxy, but should not be silent either.
	OnError func(error)
}

// Open opens (creating if needed) the audit log at path with mode 0600.
// maxBytes <= 0 or maxFiles <= 0 select the defaults.
func Open(path string, maxBytes int64, maxFiles int) (*Writer, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if maxFiles <= 0 {
		maxFiles = DefaultMaxFiles
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("audit: %w", err)
	}
	w := &Writer{path: path, maxBytes: maxBytes, maxFiles: maxFiles}
	if err := w.open(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) open() error {
	f, err := os.OpenFile(w.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	// Tighten mode in case the file pre-existed with looser permissions.
	// (No effect on Windows, where ACLs apply instead.)
	_ = f.Chmod(0o600)
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return fmt.Errorf("audit: %w", err)
	}
	w.f, w.size = f, st.Size()
	return nil
}

// Log writes one event. A zero TS is filled with the current time.
func (w *Writer) Log(e Event) {
	if e.TS.IsZero() {
		e.TS = time.Now()
	}
	e.TS = e.TS.UTC()
	line, err := json.Marshal(e)
	if err != nil {
		w.fail(err)
		return
	}
	line = append(line, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		w.fail(os.ErrClosed)
		return
	}
	if w.size > 0 && w.size+int64(len(line)) > w.maxBytes {
		if err := w.rotate(); err != nil {
			w.fail(err)
			if w.f == nil {
				return
			}
		}
	}
	n, err := w.f.Write(line)
	w.size += int64(n)
	if err != nil {
		w.fail(err)
	}
}

// rotate shifts path.(N-1) → path.N … path → path.1 and reopens path.
// Called with mu held.
func (w *Writer) rotate() error {
	if err := w.f.Close(); err != nil {
		return fmt.Errorf("audit: close for rotation: %w", err)
	}
	w.f = nil
	_ = os.Remove(w.rotated(w.maxFiles))
	for i := w.maxFiles - 1; i >= 1; i-- {
		_ = os.Rename(w.rotated(i), w.rotated(i+1))
	}
	if err := os.Rename(w.path, w.rotated(1)); err != nil && !os.IsNotExist(err) {
		// Keep logging to the oversized file rather than losing events.
		if oerr := w.open(); oerr != nil {
			return oerr
		}
		return fmt.Errorf("audit: rotate: %w", err)
	}
	return w.open()
}

func (w *Writer) rotated(i int) string { return fmt.Sprintf("%s.%d", w.path, i) }

func (w *Writer) fail(err error) {
	if w.OnError != nil {
		w.OnError(err)
	}
}

// Close closes the log file.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}
