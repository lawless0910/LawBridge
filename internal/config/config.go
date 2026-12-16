// Package config reads the user's LawBridge settings (spec section 7.5):
// session defaults, allowlist profiles and per-host profiles, from
// config.yaml next to the other LawBridge data.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/lawless0910/LawBridge/internal/proxy/policy"
	"gopkg.in/yaml.v3"
)

// FileName is the config file's name inside the LawBridge data folder.
const FileName = "config.yaml"

// Limits the guard enforces on the TTL (spec 8.3).
const (
	MinTTL = time.Minute
	MaxTTL = 24 * time.Hour
)

// Duration is a time.Duration written as "8h" or "30m" in YAML.
type Duration time.Duration

// UnmarshalYAML parses a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return fmt.Errorf("line %d: %v", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// MarshalYAML writes the duration as a string.
func (d Duration) MarshalYAML() (any, error) { return time.Duration(d).String(), nil }

// Profile is a named allowlist: domains, and whether plain http (port 80)
// is allowed for them as well as 443.
type Profile struct {
	Domains []string `yaml:"domains"`
	HTTP    bool     `yaml:"http,omitempty"`
}

// Defaults applies to every session unless a host or a flag overrides it.
type Defaults struct {
	TTL      Duration `yaml:"ttl"`
	Idle     Duration `yaml:"idle"`
	Profiles []string `yaml:"profiles"`
	// AutoDistroProfile adds the profile named after the server's distro
	// (from /etc/os-release) when one exists.
	AutoDistroProfile bool `yaml:"auto_distro_profile"`
	// SecretFileMode is how the guard protects files holding the token.
	// Only "0600" is supported for now.
	SecretFileMode string `yaml:"secret_file_mode"`
	// RateLimitMbps caps the bandwidth of a session, both ways together,
	// in megabits per second; 0 = no limit (spec 7.4).
	RateLimitMbps float64 `yaml:"rate_limit_mbps,omitempty"`
}

// Host holds settings for one server, keyed by its host name or address.
type Host struct {
	Profiles []string `yaml:"profiles,omitempty"`
}

// Config is the whole file.
type Config struct {
	Defaults   Defaults           `yaml:"defaults"`
	Profiles   map[string]Profile `yaml:"profiles"`
	Hosts      map[string]Host    `yaml:"hosts,omitempty"`
	AllowCIDRs []string           `yaml:"allow_cidrs"`
}

// Default is the built-in configuration: the package repositories of the
// common distros, picked by the server's distro.
func Default() *Config {
	return &Config{
		Defaults: Defaults{
			TTL:               Duration(8 * time.Hour),
			Idle:              Duration(30 * time.Minute),
			Profiles:          []string{"base"},
			AutoDistroProfile: true,
			SecretFileMode:    "0600",
		},
		Profiles: map[string]Profile{
			"base": {Domains: []string{}},
			// Named after the os-release ID, so AutoDistroProfile picks them.
			"ubuntu":    {Domains: []string{"archive.ubuntu.com", "*.archive.ubuntu.com", "security.ubuntu.com", "ports.ubuntu.com"}, HTTP: true},
			"debian":    {Domains: []string{"deb.debian.org", "security.debian.org"}, HTTP: true},
			"ol":        {Domains: []string{"yum.oracle.com", "*.yum.oracle.com"}},
			"rocky":     {Domains: []string{"*.rockylinux.org"}},
			"almalinux": {Domains: []string{"*.almalinux.org"}},
			"centos":    {Domains: []string{"*.centos.org"}},
			"rhel":      {Domains: []string{"cdn.redhat.com", "subscription.rhsm.redhat.com"}},
			"fedora":    {Domains: []string{"mirrors.fedoraproject.org", "dl.fedoraproject.org", "download.fedoraproject.org"}},
			"devuan":    {Domains: []string{"deb.devuan.org", "pkgmaster.devuan.org"}, HTTP: true},
			"opensuse":  {Domains: []string{"download.opensuse.org", "cdn.opensuse.org", "*.opensuse.org"}, HTTP: true},
			"sles":      {Domains: []string{"updates.suse.com", "scc.suse.com"}},
			"alpine":    {Domains: []string{"dl-cdn.alpinelinux.org"}, HTTP: true},
			// Added by hand (--profile, or hosts: in config.yaml).
			"proxmox": {Domains: []string{"download.proxmox.com", "enterprise.proxmox.com"}, HTTP: true},
			"ceph":    {Domains: []string{"download.ceph.com", "quay.io", "*.quay.io"}},
			"docker":  {Domains: []string{"registry-1.docker.io", "auth.docker.io", "production.cloudflare.docker.com", "download.docker.com"}},
			"pypi":    {Domains: []string{"pypi.org", "files.pythonhosted.org"}},
		},
		AllowCIDRs: []string{},
	}
}

// Load reads path over the defaults. A missing file is not an error: the
// defaults apply. Profiles in the file replace built-in ones of the same
// name; the others stay.
func Load(path string) (*Config, error) {
	c := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	var f Config
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	c.merge(&f, b)
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	return c, nil
}

// merge copies the settings present in the file. Fields absent from the
// file keep their defaults; raw tells "false" apart from "not written".
func (c *Config) merge(f *Config, raw []byte) {
	var present struct {
		Defaults map[string]any `yaml:"defaults"`
	}
	_ = yaml.Unmarshal(raw, &present)
	has := func(k string) bool { _, ok := present.Defaults[k]; return ok }
	if has("ttl") {
		c.Defaults.TTL = f.Defaults.TTL
	}
	if has("idle") {
		c.Defaults.Idle = f.Defaults.Idle
	}
	if has("profiles") {
		c.Defaults.Profiles = f.Defaults.Profiles
	}
	if has("auto_distro_profile") {
		c.Defaults.AutoDistroProfile = f.Defaults.AutoDistroProfile
	}
	if has("secret_file_mode") {
		c.Defaults.SecretFileMode = f.Defaults.SecretFileMode
	}
	if has("rate_limit_mbps") {
		c.Defaults.RateLimitMbps = f.Defaults.RateLimitMbps
	}
	for name, p := range f.Profiles {
		c.Profiles[name] = p
	}
	if f.Hosts != nil {
		c.Hosts = f.Hosts
	}
	if f.AllowCIDRs != nil {
		c.AllowCIDRs = f.AllowCIDRs
	}
}

// Validate checks values the rest of the app relies on.
func (c *Config) Validate() error {
	ttl := time.Duration(c.Defaults.TTL)
	if ttl < MinTTL || ttl > MaxTTL {
		return fmt.Errorf("defaults.ttl must be between %v and %v", MinTTL, MaxTTL)
	}
	if c.Defaults.Idle < 0 {
		return errors.New("defaults.idle must not be negative")
	}
	if c.Defaults.RateLimitMbps < 0 {
		return errors.New("defaults.rate_limit_mbps must not be negative")
	}
	if c.Defaults.SecretFileMode != "0600" {
		return fmt.Errorf("defaults.secret_file_mode %q is not supported; use \"0600\"", c.Defaults.SecretFileMode)
	}
	for _, name := range c.Defaults.Profiles {
		if _, ok := c.Profiles[name]; !ok {
			return fmt.Errorf("defaults.profiles: no profile named %q", name)
		}
	}
	for host, h := range c.Hosts {
		for _, name := range h.Profiles {
			if _, ok := c.Profiles[name]; !ok {
				return fmt.Errorf("hosts.%s.profiles: no profile named %q", host, name)
			}
		}
	}
	for name := range c.Profiles {
		if _, err := c.Policy([]string{name}); err != nil {
			return fmt.Errorf("profiles.%s: %v", name, err)
		}
	}
	return nil
}

// Distro identifies a server's OS, from /etc/os-release.
type Distro struct {
	ID      string   // "ubuntu"
	IDLike  []string // ["debian"]
	Version string   // "24.04"
}

// ParseOSRelease reads the fields LawBridge needs from os-release text.
func ParseOSRelease(text string) Distro {
	var d Distro
	for line := range strings.Lines(text) {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			d.ID = strings.ToLower(v)
		case "ID_LIKE":
			d.IDLike = strings.Fields(strings.ToLower(v))
		case "VERSION_ID":
			d.Version = v
		}
	}
	return d
}

// Is reports whether the distro is one of names, by ID or ID_LIKE.
func (d Distro) Is(names ...string) bool {
	return slices.ContainsFunc(append([]string{d.ID}, d.IDLike...), func(id string) bool {
		return id != "" && slices.Contains(names, id)
	})
}

// Modules picks the guard modules for a session on this distro (spec 7.2):
// the shell, the package manager and podman. zypper and apk read the
// proxy from the environment the shell module sets. The guard reports the
// ones it cannot apply on the server (podman: not-found when it is not
// there).
func (d Distro) Modules() []string {
	switch {
	case d.Is("debian", "ubuntu"):
		return []string{"shell", "apt", "podman"}
	case d.Is("rhel", "fedora", "centos", "ol"):
		if d.Version == "7" || strings.HasPrefix(d.Version, "7.") {
			return []string{"shell", "yum", "podman"}
		}
		return []string{"shell", "dnf", "podman"}
	case d.Is("suse", "opensuse", "sles"):
		return []string{"shell", "zypper", "podman"}
	case d.Is("alpine"):
		return []string{"shell", "apk", "podman"}
	}
	return []string{"shell", "podman"}
}

// ProfilesFor lists the profiles for a server: the defaults, the host's
// own, and the distro's when AutoDistroProfile is on and one is defined
// (by ID first, then ID_LIKE). host is matched as written in the config.
func (c *Config) ProfilesFor(host string, d Distro) []string {
	out := slices.Clone(c.Defaults.Profiles)
	if h, ok := c.Hosts[host]; ok {
		out = append(out, h.Profiles...)
	}
	if c.Defaults.AutoDistroProfile {
		for _, id := range append([]string{d.ID}, d.IDLike...) {
			if _, ok := c.Profiles[id]; ok && id != "" {
				out = append(out, id)
				break
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Policy builds the proxy policy for a set of profiles.
func (c *Config) Policy(profiles []string) (*policy.Policy, error) {
	var rules []policy.Rule
	for _, name := range profiles {
		p, ok := c.Profiles[name]
		if !ok {
			return nil, fmt.Errorf("no profile named %q", name)
		}
		ports := []int{policy.PortHTTPS}
		if p.HTTP {
			ports = append(ports, policy.PortHTTP)
		}
		for _, d := range p.Domains {
			rules = append(rules, policy.Rule{Pattern: d, Ports: ports})
		}
	}
	return policy.New(rules, c.AllowCIDRs)
}

// Domains lists the allowed domains of a set of profiles, for display.
func (c *Config) Domains(profiles []string) []string {
	var out []string
	for _, name := range profiles {
		out = append(out, c.Profiles[name].Domains...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// WriteDefault saves the default configuration to path, for the person to edit.
// It never overwrites an existing file.
func WriteDefault(path string) error {
	b, err := yaml.Marshal(Default())
	if err != nil {
		return err
	}
	head := "# LawBridge settings. Edit and save; the next \"Internet\" session uses them.\n" +
		"# Profiles list the domains a server may reach through this computer.\n"
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(head + string(b)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// RateLimit is the session bandwidth cap in bytes per second (0: none).
func (c *Config) RateLimit() float64 { return c.Defaults.RateLimitMbps * 1e6 / 8 }
