// Package appdir says where LawBridge keeps its files. The desktop app and
// the CLI share them: a host key trusted in one is known to the other, and
// both write the same config.yaml and audit log.
package appdir

import (
	"os"
	"path/filepath"

	"github.com/lawless0910/LawBridge/internal/config"
)

// Paths are LawBridge's files and the user's OpenSSH files it reads.
type Paths struct {
	Dir            string // %AppData%\lawbridge (or ~/.config/lawbridge)
	Sessions       string // sessions.json: the desktop app's saved servers
	Scripts        string // scripts.json: saved commands of the run tool
	Tunnels        string // tunnels.json: saved SSH tunnels of saved servers
	KnownHosts     string // LawBridge's own known_hosts (written)
	UserKnownHosts string // ~/.ssh/known_hosts (read only)
	KeyDir         string // ~/.ssh
	SSHConfig      string // ~/.ssh/config (read only)
	Config         string // config.yaml: allowlist profiles, session TTL and idle
	Audit          string // audit.jsonl: every internet session and proxy request
	Run            string // one control file per running CLI session
}

// Default returns the paths for the current user.
func Default() (Paths, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	return In(filepath.Join(cfg, "lawbridge"), filepath.Join(home, ".ssh")), nil
}

// In returns the paths for a data folder and an OpenSSH folder.
func In(dir, sshDir string) Paths {
	return Paths{
		Dir:            dir,
		Sessions:       filepath.Join(dir, "sessions.json"),
		Scripts:        filepath.Join(dir, "scripts.json"),
		Tunnels:        filepath.Join(dir, "tunnels.json"),
		KnownHosts:     filepath.Join(dir, "known_hosts"),
		UserKnownHosts: filepath.Join(sshDir, "known_hosts"),
		KeyDir:         sshDir,
		SSHConfig:      filepath.Join(sshDir, "config"),
		Config:         filepath.Join(dir, config.FileName),
		Audit:          filepath.Join(dir, "audit.jsonl"),
		Run:            filepath.Join(dir, "run"),
	}
}
