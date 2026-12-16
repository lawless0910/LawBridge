package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMissingFileGivesDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Defaults.TTL) != 8*time.Hour || time.Duration(c.Defaults.Idle) != 30*time.Minute {
		t.Errorf("defaults = %+v", c.Defaults)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestEmptyFileGivesDefaults(t *testing.T) {
	c, err := Load(write(t, "# nothing\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !c.Defaults.AutoDistroProfile || len(c.Profiles) != len(Default().Profiles) {
		t.Errorf("got %+v", c)
	}
}

func TestFileOverridesOnlyWhatItSays(t *testing.T) {
	c, err := Load(write(t, `
defaults:
  ttl: 2h
  auto_distro_profile: false
profiles:
  pypi: { domains: [pypi.org, files.pythonhosted.org] }
  debian: { domains: [deb.debian.org] }
hosts:
  10.0.0.5:
    profiles: [pypi]
`))
	if err != nil {
		t.Fatal(err)
	}
	if time.Duration(c.Defaults.TTL) != 2*time.Hour {
		t.Errorf("ttl = %v", time.Duration(c.Defaults.TTL))
	}
	if time.Duration(c.Defaults.Idle) != 30*time.Minute {
		t.Errorf("idle lost its default: %v", time.Duration(c.Defaults.Idle))
	}
	if c.Defaults.AutoDistroProfile {
		t.Error("auto_distro_profile: false was ignored")
	}
	if _, ok := c.Profiles["ubuntu"]; !ok {
		t.Error("built-in ubuntu profile was dropped")
	}
	if got := c.Profiles["debian"]; got.HTTP || len(got.Domains) != 1 {
		t.Errorf("debian not replaced: %+v", got)
	}
	got := c.ProfilesFor("10.0.0.5", Distro{ID: "ubuntu"})
	if want := []string{"base", "pypi"}; !slices.Equal(got, want) {
		t.Errorf("ProfilesFor = %v, want %v (auto distro is off)", got, want)
	}
}

func TestBadFiles(t *testing.T) {
	for name, text := range map[string]string{
		"unknown key":         "defaults:\n  tll: 2h\n",
		"bad duration":        "defaults:\n  ttl: soon\n",
		"ttl too long":        "defaults:\n  ttl: 48h\n",
		"ttl too short":       "defaults:\n  ttl: 10s\n",
		"unknown profile":     "defaults:\n  profiles: [nope]\n",
		"host profile":        "hosts:\n  a:\n    profiles: [nope]\n",
		"bad domain":          "profiles:\n  x: { domains: ['bad domain'] }\n",
		"bad wildcard":        "profiles:\n  x: { domains: ['*.com'] }\n",
		"bad cidr":            "allow_cidrs: [10.0.0.0/33]\n",
		"secret mode 0644":    "defaults:\n  secret_file_mode: \"0644\"\n",
		"not yaml":            "defaults: [\n",
		"profiles not a map":  "profiles: [a, b]\n",
		"negative rate limit": "defaults:\n  rate_limit_mbps: -1\n",
	} {
		if _, err := Load(write(t, text)); err == nil {
			t.Errorf("%s: loaded without error", name)
		}
	}
}

func TestProfilesForDistro(t *testing.T) {
	c := Default()
	for _, tc := range []struct {
		os   string
		want []string
	}{
		{"ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\n", []string{"base", "ubuntu"}},
		{"ID=debian\nVERSION_ID=\"12\"\n", []string{"base", "debian"}},
		{"ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n", []string{"base", "ubuntu"}},
		{"ID=\"rocky\"\nID_LIKE=\"rhel centos fedora\"\n", []string{"base", "rocky"}},
		{"ID=\"almalinux\"\nID_LIKE=\"rhel centos fedora\"\n", []string{"almalinux", "base"}},
		{"ID=ol\nID_LIKE=fedora\n", []string{"base", "ol"}},
		{"ID=alpine\n", []string{"alpine", "base"}},
		{"ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n", []string{"base", "opensuse"}},
		{"ID=devuan\nID_LIKE=debian\n", []string{"base", "devuan"}},
		{"ID=arch\n", []string{"base"}},
		{"", []string{"base"}},
	} {
		if got := c.ProfilesFor("h", ParseOSRelease(tc.os)); !slices.Equal(got, tc.want) {
			t.Errorf("%q: got %v, want %v", tc.os, got, tc.want)
		}
	}
	if d := ParseOSRelease("ID=ubuntu\nVERSION_ID=\"24.04\"\n"); d.Version != "24.04" {
		t.Errorf("version = %q", d.Version)
	}
}

func TestDistroModules(t *testing.T) {
	for os, want := range map[string]string{
		"ID=ubuntu\nID_LIKE=debian\n": "shell,apt,podman",
		"ID=debian\n":                 "shell,apt,podman",
		"ID=rocky\nID_LIKE=\"rhel centos fedora\"\nVERSION_ID=9.4\n": "shell,dnf,podman",
		"ID=centos\nID_LIKE=\"rhel fedora\"\nVERSION_ID=7\n":         "shell,yum,podman",
		"ID=ol\nID_LIKE=fedora\nVERSION_ID=7.9\n":                    "shell,yum,podman",
		"ID=ol\nVERSION_ID=8.9\n":                                    "shell,dnf,podman",
		"ID=rhel\nVERSION_ID=70.1\n":                                 "shell,dnf,podman",
		"ID=alpine\n":                                                "shell,apk,podman",
		"ID=\"opensuse-leap\"\nID_LIKE=\"suse opensuse\"\n":          "shell,zypper,podman",
		"ID=\"sles\"\nID_LIKE=\"suse\"\n":                            "shell,zypper,podman",
		"ID=arch\n":                                                  "shell,podman",
		"":                                                           "shell,podman",
	} {
		if got := strings.Join(ParseOSRelease(os).Modules(), ","); got != want {
			t.Errorf("%q: %s, want %s", os, got, want)
		}
	}
}

func TestPolicyFromProfiles(t *testing.T) {
	c := Default()
	p, err := c.Policy([]string{"base", "ubuntu"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host string
		port int
		ok   bool
	}{
		{"archive.ubuntu.com", 80, true},
		{"vn.archive.ubuntu.com", 443, true},
		{"security.ubuntu.com", 80, true},
		{"archive.ubuntu.com", 22, false},
		{"deb.debian.org", 443, false},
		{"example.com", 443, false},
	} {
		_, err := p.CheckTarget(tc.host, tc.port)
		if (err == nil) != tc.ok {
			t.Errorf("%s:%d: err = %v", tc.host, tc.port, err)
		}
	}
	if _, err := c.Policy([]string{"nope"}); err == nil {
		t.Error("unknown profile accepted")
	}
	if got := c.Domains([]string{"debian"}); !slices.Equal(got, []string{"deb.debian.org", "security.debian.org"}) {
		t.Errorf("Domains = %v", got)
	}
}

func TestWriteDefault(t *testing.T) {
	p := filepath.Join(t.TempDir(), FileName)
	if err := WriteDefault(p); err != nil {
		t.Fatal(err)
	}
	c, err := Load(p)
	if err != nil {
		t.Fatalf("the written default does not load: %v", err)
	}
	if !slices.Equal(c.ProfilesFor("x", Distro{ID: "debian"}), []string{"base", "debian"}) {
		t.Errorf("round trip lost profiles: %+v", c.Profiles)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "ttl: 8h0m0s") {
		t.Errorf("unexpected file:\n%s", b)
	}
	if err := WriteDefault(p); err == nil {
		t.Error("WriteDefault overwrote an existing file")
	}
}

func TestRateLimit(t *testing.T) {
	c, err := Load(write(t, "defaults:\n  rate_limit_mbps: 8\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := c.RateLimit(); got != 1e6 {
		t.Errorf("8 Mbps = %v bytes/s, want 1e6", got)
	}
	if Default().RateLimit() != 0 {
		t.Error("the default has a rate limit")
	}
}
