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

// Script is a saved command or script for the run-on-many-servers tool.
// It lives on this machine only.
type Script struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Body string `json:"body"`
	Sudo bool   `json:"sudo,omitempty"` // run it through sudo by default
}

// Limits on a saved script.
const (
	MaxScriptName  = 100
	MaxScriptBytes = 256 << 10
)

type scriptDoc struct {
	Version int      `json:"version"`
	Scripts []Script `json:"scripts"`
}

// ErrScriptNotFound is returned for an unknown script ID.
var ErrScriptNotFound = errors.New("script not found")

// Scripts reads and writes scripts.json. Safe for concurrent use within
// one process.
type Scripts struct {
	path string
	mu   sync.Mutex
}

// NewScripts returns a script store backed by path (created on first save).
func NewScripts(path string) *Scripts { return &Scripts{path: path} }

func (s *Scripts) load() (scriptDoc, error) {
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return scriptDoc{Version: fileVersion}, nil
	}
	if err != nil {
		return scriptDoc{}, err
	}
	var doc scriptDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		return scriptDoc{}, fmt.Errorf("%s is not valid JSON: %w", s.path, err)
	}
	if doc.Version > fileVersion {
		return scriptDoc{}, fmt.Errorf("%s was written by a newer LawBridge (version %d)", s.path, doc.Version)
	}
	return doc, nil
}

// List returns all scripts sorted by name.
func (s *Scripts) List() ([]Script, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return nil, err
	}
	out := slices.Clone(doc.Scripts)
	slices.SortStableFunc(out, func(a, b Script) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if out == nil {
		out = []Script{}
	}
	return out, nil
}

// Save validates and stores a script: a new one when ID is empty, else it
// replaces the script with that ID. A new script named like an existing
// one replaces it. It returns the stored value.
func (s *Scripts) Save(in Script) (Script, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Body = strings.ReplaceAll(in.Body, "\r\n", "\n")
	switch {
	case in.Name == "":
		return Script{}, errors.New("script name is empty")
	case utf8.RuneCountInString(in.Name) > MaxScriptName:
		return Script{}, fmt.Errorf("script name is longer than %d characters", MaxScriptName)
	case strings.TrimSpace(in.Body) == "":
		return Script{}, errors.New("script is empty")
	case len(in.Body) > MaxScriptBytes:
		return Script{}, fmt.Errorf("script is larger than %d KiB", MaxScriptBytes>>10)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return Script{}, err
	}
	i := -1
	if in.ID != "" {
		i = slices.IndexFunc(doc.Scripts, func(x Script) bool { return x.ID == in.ID })
		if i < 0 {
			return Script{}, ErrScriptNotFound
		}
	} else {
		i = slices.IndexFunc(doc.Scripts, func(x Script) bool { return strings.EqualFold(x.Name, in.Name) })
		if i >= 0 {
			in.ID = doc.Scripts[i].ID
		} else {
			in.ID = newID()
		}
	}
	if j := slices.IndexFunc(doc.Scripts, func(x Script) bool { return x.ID != in.ID && strings.EqualFold(x.Name, in.Name) }); j >= 0 {
		return Script{}, fmt.Errorf("another script is already named %q", doc.Scripts[j].Name)
	}
	if i >= 0 {
		doc.Scripts[i] = in
	} else {
		doc.Scripts = append(doc.Scripts, in)
	}
	doc.Version = fileVersion
	if err := writeJSON(s.path, doc); err != nil {
		return Script{}, err
	}
	return in, nil
}

// Delete removes a script.
func (s *Scripts) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	doc, err := s.load()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(doc.Scripts, func(x Script) bool { return x.ID == id })
	if i < 0 {
		return ErrScriptNotFound
	}
	doc.Scripts = slices.Delete(doc.Scripts, i, i+1)
	doc.Version = fileVersion
	return writeJSON(s.path, doc)
}
