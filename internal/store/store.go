// Package store keeps the saved SSH sessions of the desktop app in a JSON
// file. It never stores passwords or passphrases.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/lawless0910/LawBridge/internal/sshhost"
	"github.com/lawless0910/LawBridge/internal/sshx"
)

// Session is one saved connection.
type Session struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	User    string `json:"user"`
	KeyPath string `json:"key_path,omitempty"`
	// Jump is the ProxyJump list (host,host or none); "" uses ~/.ssh/config.
	Jump string `json:"jump,omitempty"`
}

// Target returns the session's SSH target.
func (s Session) Target() sshx.Target {
	return sshx.Target{User: s.User, Host: s.Host, Port: s.Port}
}

const fileVersion = 1

type document struct {
	Version  int       `json:"version"`
	Sessions []Session `json:"sessions"`
}

// ErrNotFound is returned for an unknown session ID.
var ErrNotFound = errors.New("session not found")

// Store reads and writes sessions.json. Safe for concurrent use within one
// process.
type Store struct {
	path string
	mu   sync.Mutex
}

// New returns a store backed by path (created on first save).
func New(path string) *Store { return &Store{path: path} }

// Path is the backing file.
func (s *Store) Path() string { return s.path }

func (s *Store) load() (document, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return document{Version: fileVersion}, nil
	}
	if err != nil {
		return document{}, err
	}
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		// Never overwrite a file we cannot read: the person may fix it by hand.
		return document{}, fmt.Errorf("%s is not valid JSON: %w", s.path, err)
	}
	if doc.Version > fileVersion {
		return document{}, fmt.Errorf("%s was written by a newer LawBridge (version %d)", s.path, doc.Version)
	}
	return doc, nil
}

func (s *Store) write(doc document) error {
	doc.Version = fileVersion
	return writeJSON(s.path, doc)
}

// writeJSON replaces path with v as indented JSON, through a temporary
// file so that a crash never leaves half a file.
func writeJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(filepath.Base(path), ".json")+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// List returns all sessions sorted by name.
func (s *Store) List() ([]Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return nil, err
	}
	out := slices.Clone(doc.Sessions)
	slices.SortStableFunc(out, func(a, b Session) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if out == nil {
		out = []Session{}
	}
	return out, nil
}

// Get returns one session.
func (s *Store) Get(id string) (Session, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return Session{}, err
	}
	for _, x := range doc.Sessions {
		if x.ID == id {
			return x, nil
		}
	}
	return Session{}, ErrNotFound
}

// Save validates and stores a session: a new one when ID is empty, else it
// replaces the session with that ID. It returns the stored value.
func (s *Store) Save(in Session) (Session, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Host = strings.TrimSpace(in.Host)
	in.User = strings.TrimSpace(in.User)
	in.KeyPath = strings.TrimSpace(in.KeyPath)
	in.Jump = strings.TrimSpace(in.Jump)
	if in.Port == 0 {
		in.Port = sshx.DefaultPort
	}
	if err := in.Target().Validate(); err != nil {
		return Session{}, err
	}
	if err := sshhost.ValidJump(in.Jump); err != nil {
		return Session{}, err
	}
	if in.Name == "" {
		in.Name = in.Target().String()
	}
	if utf8.RuneCountInString(in.Name) > 100 {
		return Session{}, errors.New("name is longer than 100 characters")
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return Session{}, err
	}
	if in.ID == "" {
		in.ID = newID()
		doc.Sessions = append(doc.Sessions, in)
	} else {
		i := slices.IndexFunc(doc.Sessions, func(x Session) bool { return x.ID == in.ID })
		if i < 0 {
			return Session{}, ErrNotFound
		}
		doc.Sessions[i] = in
	}
	if err := s.write(doc); err != nil {
		return Session{}, err
	}
	return in, nil
}

// Delete removes a session.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(doc.Sessions, func(x Session) bool { return x.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	doc.Sessions = slices.Delete(doc.Sessions, i, i+1)
	return s.write(doc)
}

func newID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}
