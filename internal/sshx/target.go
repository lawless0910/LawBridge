// Package sshx is LawBridge's SSH client layer: target parsing, host key
// verification against known_hosts, authentication (key files, ssh-agent,
// password / keyboard-interactive through a Prompter), keepalive and PTY
// shells. It never requests agent forwarding, X11 or any other forwarding.
package sshx

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"unicode"
)

// DefaultPort is the standard SSH port.
const DefaultPort = 22

// Target identifies an SSH server and the account to log in as.
type Target struct {
	User string
	Host string
	Port int
}

// ParseTarget parses "user@host", "user@host:port", "user@[v6addr]:port",
// "host" or a bare IPv6 address. The port defaults to 22. The user may be
// empty; Validate requires it.
func ParseTarget(s string) (Target, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Target{}, errors.New("empty target")
	}
	t := Target{Port: DefaultPort}
	if i := strings.LastIndex(s, "@"); i >= 0 {
		t.User, s = s[:i], s[i+1:]
		if t.User == "" {
			return Target{}, errors.New("empty user before @")
		}
	}
	switch {
	case strings.HasPrefix(s, "["):
		end := strings.Index(s, "]")
		if end < 0 {
			return Target{}, fmt.Errorf("missing ] in %q", s)
		}
		t.Host = s[1:end]
		if rest := s[end+1:]; rest != "" {
			p, ok := strings.CutPrefix(rest, ":")
			if !ok {
				return Target{}, fmt.Errorf("unexpected %q after ]", rest)
			}
			port, err := parsePort(p)
			if err != nil {
				return Target{}, err
			}
			t.Port = port
		}
	case strings.Count(s, ":") == 1:
		h, p, _ := strings.Cut(s, ":")
		port, err := parsePort(p)
		if err != nil {
			return Target{}, err
		}
		t.Host, t.Port = h, port
	default: // plain host, or a bare IPv6 address without port
		t.Host = s
	}
	if err := t.validateHostPort(); err != nil {
		return Target{}, err
	}
	if t.User != "" {
		if err := validateUser(t.User); err != nil {
			return Target{}, err
		}
	}
	return t, nil
}

func parsePort(p string) (int, error) {
	port, err := strconv.Atoi(p)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("invalid port %q", p)
	}
	return port, nil
}

// Validate checks that the target is complete and well-formed.
func (t Target) Validate() error {
	if t.User == "" {
		return errors.New("user is required")
	}
	if err := validateUser(t.User); err != nil {
		return err
	}
	return t.validateHostPort()
}

func (t Target) validateHostPort() error {
	if t.Host == "" {
		return errors.New("host is required")
	}
	if len(t.Host) > 253 {
		return errors.New("host name too long")
	}
	for _, r := range t.Host {
		if unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("/\\@[]'\"`", r) {
			return fmt.Errorf("invalid character %q in host", r)
		}
	}
	if t.Port < 1 || t.Port > 65535 {
		return fmt.Errorf("invalid port %d", t.Port)
	}
	return nil
}

func validateUser(u string) error {
	if len(u) > 128 {
		return errors.New("user name too long")
	}
	for _, r := range u {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return fmt.Errorf("invalid character %q in user", r)
		}
	}
	return nil
}

// Addr is the host:port to dial.
func (t Target) Addr() string {
	return net.JoinHostPort(t.Host, strconv.Itoa(t.Port))
}

// String formats the target as user@host[:port]; the port is omitted when 22.
func (t Target) String() string {
	var b strings.Builder
	if t.User != "" {
		b.WriteString(t.User)
		b.WriteByte('@')
	}
	host := t.Host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	b.WriteString(host)
	if t.Port != 0 && t.Port != DefaultPort {
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(t.Port))
	}
	return b.String()
}
