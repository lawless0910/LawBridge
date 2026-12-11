// Package sshconfig reads the OpenSSH client options LawBridge honours for a
// host (spec 7.2): HostName, User, Port, IdentityFile and ProxyJump.
//
// It follows ssh_config(5): keywords are case-insensitive, the first value
// found for an option wins (IdentityFile accumulates), Host blocks match
// with "*", "?" and "!" patterns, and Include works at the top level and
// inside blocks. Match blocks are evaluated for "all", "host",
// "originalhost", "user" and "localuser"; a Match with any other criterion
// (exec, canonical, ...) never applies. ProxyCommand cannot be honoured and
// is reported, so callers can refuse instead of connecting differently
// from ssh.
package sshconfig

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Host is what the configuration says about one host.
type Host struct {
	Alias         string   // as typed
	HostName      string   // the name to connect to; Alias when not set
	User          string   // "" when not set
	Port          int      // 0 when not set
	IdentityFiles []string // with ~ and tokens expanded, in order
	// ProxyJump lists the jump hosts, first to last, as written
	// ([user@]host[:port] or an alias); empty when not set or "none".
	ProxyJump []string
	// NoAgent: IdentitiesOnly yes or IdentityAgent none, so keys come only
	// from the identity files, never from ssh-agent.
	NoAgent bool
	// Unsupported names options set for this host that LawBridge cannot
	// honour (ProxyCommand).
	Unsupported []string
}

// Config is a parsed configuration file with its includes.
type Config struct {
	entries []entry
	// LocalUser and HomeDir expand %u, %d and ~; they default to the
	// current user.
	LocalUser string
	HomeDir   string
}

// cond decides whether the options under a Host or Match line apply.
type cond struct {
	host  []string // Host patterns; nil with match also nil: always
	match []matchCrit
	never bool // a Match with an unsupported criterion
}

type matchCrit struct {
	kind     string // all, host, originalhost, user, localuser
	patterns []string
}

type entry struct {
	cond  cond
	key   string // lower case
	value string // first argument, unquoted
	file  string
	line  int
}

// maxDepth bounds Include nesting, as in OpenSSH.
const maxDepth = 16

// Load reads path (normally ~/.ssh/config). A missing file, or no path, is
// an empty configuration. Relative Include paths are taken from the folder
// of path.
func Load(path string) (*Config, error) {
	c := &Config{}
	c.defaults()
	if path == "" {
		return c, nil
	}
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if err := c.parse(f, path, cond{}, 0); err != nil {
		return nil, err
	}
	return c, nil
}

// Parse reads a configuration from r; name is used in errors and as the
// base for relative Include paths.
func Parse(r io.Reader, name string) (*Config, error) {
	c := &Config{}
	c.defaults()
	if err := c.parse(r, name, cond{}, 0); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) defaults() {
	if home, err := os.UserHomeDir(); err == nil {
		c.HomeDir = home
	}
	c.LocalUser = localUser()
}

// CurrentUser is the name of the user running LawBridge, as ssh uses it for
// the default login name and %u.
func CurrentUser() string { return localUser() }

func localUser() string {
	for _, k := range []string{"USER", "USERNAME", "LOGNAME"} {
		if u := os.Getenv(k); u != "" {
			if i := strings.LastIndexByte(u, '\\'); i >= 0 { // DOMAIN\user
				u = u[i+1:]
			}
			return u
		}
	}
	return ""
}

func (c *Config) parse(r io.Reader, name string, outer cond, depth int) error {
	if depth > maxDepth {
		return fmt.Errorf("%s: Include nested too deeply", name)
	}
	cur := outer
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 4096), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		key, args, err := splitLine(sc.Text())
		if err != nil {
			return fmt.Errorf("%s:%d: %v", name, n, err)
		}
		if key == "" {
			continue
		}
		switch key {
		case "host":
			if len(args) == 0 {
				return fmt.Errorf("%s:%d: Host without patterns", name, n)
			}
			cur = cond{host: lowerAll(args)}
		case "match":
			cd, err := parseMatch(args)
			if err != nil {
				return fmt.Errorf("%s:%d: %v", name, n, err)
			}
			cur = cd
		case "include":
			for _, a := range args {
				if err := c.include(a, name, cur, depth); err != nil {
					return err
				}
			}
		default:
			if len(args) == 0 {
				return fmt.Errorf("%s:%d: %s without a value", name, n, key)
			}
			c.entries = append(c.entries, entry{cond: cur, key: key, value: args[0], file: name, line: n})
		}
	}
	return sc.Err()
}

func (c *Config) include(pattern, from string, cd cond, depth int) error {
	p := c.expandTilde(pattern)
	if !filepath.IsAbs(p) {
		p = filepath.Join(filepath.Dir(from), p)
	}
	files, err := filepath.Glob(p)
	if err != nil {
		return fmt.Errorf("%s: Include %s: %v", from, pattern, err)
	}
	sort.Strings(files)
	for _, f := range files {
		if st, err := os.Stat(f); err != nil || st.IsDir() {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			return err
		}
		err = c.parse(fh, f, cd, depth+1)
		fh.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func parseMatch(args []string) (cond, error) {
	if len(args) == 0 {
		return cond{}, errors.New("Match without criteria")
	}
	var cd cond
	for i := 0; i < len(args); i++ {
		kind := strings.ToLower(args[i])
		switch kind {
		case "all":
			cd.match = append(cd.match, matchCrit{kind: "all"})
		case "host", "originalhost", "user", "localuser":
			if i+1 >= len(args) {
				return cond{}, fmt.Errorf("Match %s without patterns", kind)
			}
			i++
			cd.match = append(cd.match, matchCrit{kind: kind, patterns: lowerAll(strings.Split(args[i], ","))})
		case "canonical", "final":
			cd.never = true
		default: // exec, localnetwork, tagged, ...: take an argument
			cd.never = true
			i++
		}
	}
	return cd, nil
}

// splitLine returns the lower-case keyword and its arguments, or "" for a
// blank or comment line. "Key value", "Key=value" and "Key = value" are
// accepted; double quotes group words.
func splitLine(line string) (string, []string, error) {
	s := strings.TrimSpace(line)
	if s == "" || s[0] == '#' {
		return "", nil, nil
	}
	end := strings.IndexAny(s, " \t=")
	if end < 0 {
		return strings.ToLower(s), nil, nil
	}
	key := strings.ToLower(s[:end])
	rest := strings.TrimLeft(s[end:], " \t")
	if strings.HasPrefix(rest, "=") {
		rest = strings.TrimLeft(rest[1:], " \t")
	}
	var args []string
	for rest != "" {
		if rest[0] == '#' { // the rest of the line is a comment
			break
		}
		if rest[0] == '"' {
			j := strings.IndexByte(rest[1:], '"')
			if j < 0 {
				return "", nil, errors.New("unterminated quote")
			}
			args = append(args, rest[1:1+j])
			rest = strings.TrimLeft(rest[2+j:], " \t")
			continue
		}
		j := strings.IndexAny(rest, " \t")
		if j < 0 {
			args = append(args, rest)
			break
		}
		args = append(args, rest[:j])
		rest = strings.TrimLeft(rest[j:], " \t")
	}
	return key, args, nil
}

func lowerAll(a []string) []string {
	out := make([]string, len(a))
	for i, s := range a {
		out[i] = strings.ToLower(s)
	}
	return out
}

// Lookup applies the configuration to alias, the host as typed.
func (c *Config) Lookup(alias string) Host {
	h := Host{Alias: alias}
	seen := map[string]bool{}
	for _, e := range c.entries {
		if !c.applies(e.cond, alias, h) {
			continue
		}
		if e.key == "identityfile" {
			h.IdentityFiles = append(h.IdentityFiles, e.value)
			continue
		}
		if seen[e.key] {
			continue
		}
		seen[e.key] = true
		switch e.key {
		case "hostname":
			h.HostName = expand(e.value, map[byte]string{'h': alias})
		case "user":
			h.User = e.value
		case "port":
			if p, err := strconv.Atoi(e.value); err == nil && p > 0 && p < 65536 {
				h.Port = p
			}
		case "proxyjump":
			if !strings.EqualFold(e.value, "none") {
				for _, j := range strings.Split(e.value, ",") {
					if j = strings.TrimSpace(j); j != "" {
						h.ProxyJump = append(h.ProxyJump, j)
					}
				}
			}
		case "identitiesonly":
			if strings.EqualFold(e.value, "yes") {
				h.NoAgent = true
			}
		case "identityagent":
			if strings.EqualFold(e.value, "none") {
				h.NoAgent = true
			}
		case "proxycommand":
			if !strings.EqualFold(e.value, "none") {
				h.Unsupported = append(h.Unsupported, "ProxyCommand")
			}
		}
	}
	if h.HostName == "" {
		h.HostName = alias
	}
	return h
}

// IdentityFiles expands ~ and the %-tokens of the host's IdentityFile
// values for a connection as user to port.
func (c *Config) IdentityFiles(h Host, user string, port int) []string {
	tokens := map[byte]string{
		'd': c.HomeDir, 'h': h.HostName, 'n': h.Alias, 'p': strconv.Itoa(port),
		'r': user, 'u': c.LocalUser,
	}
	var out []string
	for _, f := range h.IdentityFiles {
		if strings.EqualFold(f, "none") {
			continue
		}
		out = append(out, c.expandTilde(expand(f, tokens)))
	}
	return out
}

func (c *Config) applies(cd cond, alias string, h Host) bool {
	if cd.never {
		return false
	}
	if cd.host != nil && !matchList(cd.host, strings.ToLower(alias)) {
		return false
	}
	for _, m := range cd.match {
		var subject string
		switch m.kind {
		case "all":
			continue
		case "host":
			subject = h.HostName
			if subject == "" {
				subject = alias
			}
		case "originalhost":
			subject = alias
		case "user":
			subject = h.User
			if subject == "" {
				subject = c.LocalUser
			}
		case "localuser":
			subject = c.LocalUser
		}
		if !matchList(m.patterns, strings.ToLower(subject)) {
			return false
		}
	}
	return true
}

// matchList: some pattern matches and no negated one does.
func matchList(patterns []string, s string) bool {
	ok := false
	for _, p := range patterns {
		if neg, found := strings.CutPrefix(p, "!"); found {
			if wildcard(neg, s) {
				return false
			}
			continue
		}
		if wildcard(p, s) {
			ok = true
		}
	}
	return ok
}

// wildcard matches s against p, where "*" is any run and "?" one byte.
func wildcard(p, s string) bool {
	for len(p) > 0 {
		switch p[0] {
		case '*':
			for p != "" && p[0] == '*' {
				p = p[1:]
			}
			if p == "" {
				return true
			}
			for i := 0; i <= len(s); i++ {
				if wildcard(p, s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
		default:
			if s == "" || p[0] != s[0] {
				return false
			}
		}
		p, s = p[1:], s[1:]
	}
	return s == ""
}

// expand replaces %x tokens; "%%" is a percent sign and unknown tokens
// are left alone.
func expand(s string, tokens map[byte]string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '%' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		if s[i] == '%' {
			b.WriteByte('%')
		} else if v, ok := tokens[s[i]]; ok {
			b.WriteString(v)
		} else {
			b.WriteByte('%')
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func (c *Config) expandTilde(p string) string {
	if p == "~" {
		return c.HomeDir
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		return filepath.Join(c.HomeDir, p[2:])
	}
	return p
}
