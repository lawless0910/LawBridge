package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Tunnel kinds.
const (
	TunnelLocal = "local" // ssh -L: a port here reaches Host:HostPort from the server
	TunnelSocks = "socks" // ssh -D: a SOCKS5 proxy here going out through the server
)

// Tunnel is a saved SSH tunnel of a saved server. Its port on this
// computer always listens on 127.0.0.1 only.
type Tunnel struct {
	ID        string `json:"id"`
	SessionID string `json:"session_id"`
	Name      string `json:"name,omitempty"`
	Kind      string `json:"kind"`
	Port      int    `json:"port"`                // on this computer
	Host      string `json:"host,omitempty"`      // local: as the server sees it
	HostPort  int    `json:"host_port,omitempty"` // local
	Auto      bool   `json:"auto,omitempty"`      // start when the server connects
}

// Check validates t, filling in nothing.
func (t Tunnel) Check() error {
	switch {
	case utf8.RuneCountInString(t.Name) > 60:
		return errors.New("tên tunnel dài quá 60 ký tự")
	case t.Port < 1 || t.Port > 65535:
		return fmt.Errorf("cổng trên máy này không hợp lệ: %d", t.Port)
	}
	switch t.Kind {
	case TunnelLocal:
		if err := checkTunnelHost(t.Host); err != nil {
			return err
		}
		if t.HostPort < 1 || t.HostPort > 65535 {
			return fmt.Errorf("cổng đích không hợp lệ: %d", t.HostPort)
		}
	case TunnelSocks:
		if t.Host != "" || t.HostPort != 0 {
			return errors.New("tunnel SOCKS không có máy đích")
		}
	default:
		return fmt.Errorf("loại tunnel không rõ: %q", t.Kind)
	}
	return nil
}

func checkTunnelHost(h string) error {
	if h == "" || len(h) > 253 || strings.HasPrefix(h, "-") {
		return fmt.Errorf("máy đích không hợp lệ: %q", h)
	}
	for _, r := range h {
		ok := r == '.' || r == '-' || r == '_' || r == ':' || r == '%' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !ok {
			return fmt.Errorf("máy đích không hợp lệ: %q", h)
		}
	}
	return nil
}

type tunnelDoc struct {
	Version int      `json:"version"`
	Tunnels []Tunnel `json:"tunnels"`
}

// ErrTunnelNotFound is returned for an unknown tunnel ID.
var ErrTunnelNotFound = errors.New("tunnel not found")

// Tunnels reads and writes tunnels.json. Safe for concurrent use within
// one process.
type Tunnels struct {
	path string
	mu   sync.Mutex
}

// NewTunnels returns a tunnel store backed by path (created on first save).
func NewTunnels(path string) *Tunnels { return &Tunnels{path: path} }

func (s *Tunnels) load() (tunnelDoc, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return tunnelDoc{Version: fileVersion}, nil
	}
	if err != nil {
		return tunnelDoc{}, err
	}
	var doc tunnelDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return tunnelDoc{}, fmt.Errorf("%s is not valid JSON: %w", s.path, err)
	}
	if doc.Version > fileVersion {
		return tunnelDoc{}, fmt.Errorf("%s was written by a newer LawBridge (version %d)", s.path, doc.Version)
	}
	return doc, nil
}

// List returns the tunnels of a saved server, by port.
func (s *Tunnels) List(sessionID string) ([]Tunnel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return nil, err
	}
	out := []Tunnel{}
	for _, t := range doc.Tunnels {
		if t.SessionID == sessionID {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b Tunnel) int { return a.Port - b.Port })
	return out, nil
}

// Save validates and stores a tunnel: a new one when ID is empty, else it
// replaces the one with that ID. Two tunnels of a server cannot share a
// port. It returns the stored value.
func (s *Tunnels) Save(in Tunnel) (Tunnel, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Host = strings.TrimSpace(in.Host)
	if in.SessionID == "" {
		return Tunnel{}, errors.New("tunnel has no server")
	}
	if err := in.Check(); err != nil {
		return Tunnel{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return Tunnel{}, err
	}
	i := -1
	if in.ID != "" {
		i = slices.IndexFunc(doc.Tunnels, func(x Tunnel) bool { return x.ID == in.ID })
		if i < 0 {
			return Tunnel{}, ErrTunnelNotFound
		}
		if doc.Tunnels[i].SessionID != in.SessionID {
			return Tunnel{}, errors.New("tunnel belongs to another server")
		}
	} else {
		in.ID = newID()
	}
	if slices.ContainsFunc(doc.Tunnels, func(x Tunnel) bool {
		return x.ID != in.ID && x.SessionID == in.SessionID && x.Port == in.Port
	}) {
		return Tunnel{}, fmt.Errorf("server này đã có tunnel ở cổng %d", in.Port)
	}
	if i >= 0 {
		doc.Tunnels[i] = in
	} else {
		doc.Tunnels = append(doc.Tunnels, in)
	}
	doc.Version = fileVersion
	if err := writeJSON(s.path, doc); err != nil {
		return Tunnel{}, err
	}
	return in, nil
}

// Delete removes a tunnel.
func (s *Tunnels) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(doc.Tunnels, func(x Tunnel) bool { return x.ID == id })
	if i < 0 {
		return ErrTunnelNotFound
	}
	doc.Tunnels = slices.Delete(doc.Tunnels, i, i+1)
	return writeJSON(s.path, doc)
}

// DeleteSession removes every tunnel of a saved server, when it goes.
func (s *Tunnels) DeleteSession(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	n := len(doc.Tunnels)
	doc.Tunnels = slices.DeleteFunc(doc.Tunnels, func(x Tunnel) bool { return x.SessionID == sessionID })
	if len(doc.Tunnels) == n {
		return nil
	}
	return writeJSON(s.path, doc)
}
