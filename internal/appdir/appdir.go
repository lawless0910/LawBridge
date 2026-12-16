// Package appdir says where LawOps keeps its files. The desktop app and
// the CLI share them: a host key trusted in one is known to the other, and
// both write the same config.yaml and audit log.
package appdir

import (
	"os"
	"path/filepath"

	"github.com/lawless0910/LawOps/internal/config"
)

// Paths are LawOps's files and the user's OpenSSH files it reads.
type Paths struct {
	Dir            string // %AppData%\lawops (or ~/.config/lawops)
	Sessions       string // sessions.json: the desktop app's saved servers
	Scripts        string // scripts.json: saved commands of the run tool
	Tunnels        string // tunnels.json: saved SSH tunnels of saved servers
	KnownHosts     string // LawOps's own known_hosts (written)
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
	dir := filepath.Join(cfg, "lawops")
	adopt(filepath.Join(cfg, oldName), dir)
	return In(dir, filepath.Join(home, ".ssh")), nil
}

// oldName is the data folder's name before the app was renamed LawOps.
const oldName = "lawbridge"

// adopt moves the data folder of the app's old name to dir, so saved
// servers, trusted host keys and settings carry over. It does nothing once
// dir exists. When the folder cannot be moved (a file in it is still open),
// its files are copied instead and the old folder is left as it was.
func adopt(old, dir string) {
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return
	}
	fi, err := os.Lstat(old)
	if err != nil || !fi.IsDir() {
		return
	}
	if os.Rename(old, dir) == nil {
		return
	}
	entries, err := os.ReadDir(old)
	if err != nil || os.MkdirAll(dir, 0o700) != nil {
		return
	}
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue // run/ holds control files of running sessions only
		}
		data, err := os.ReadFile(filepath.Join(old, e.Name()))
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, e.Name()), data, 0o600)
		}
	}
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
