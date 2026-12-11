// Package guard embeds the server-side files of LawBridge: the
// lawbridge-guard script, the boot sweep unit and the scripts that install
// and remove them (docs/SPEC.md, section 8).
package guard

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
)

// Path is where lawbridge-guard is installed on a server.
const Path = "/usr/local/sbin/lawbridge-guard"

var (
	//go:embed lawbridge-guard
	script []byte
	//go:embed lawbridge-sweep.service
	sweepUnit []byte
	//go:embed install.sh
	installScript []byte
	//go:embed uninstall.sh
	uninstallScript []byte
)

// Script is lawbridge-guard.
func Script() []byte { return clone(script) }

// SweepUnit is lawbridge-sweep.service.
func SweepUnit() []byte { return clone(sweepUnit) }

// InstallScript installs the guard: sh install.sh STAGE USER SHA256.
func InstallScript() []byte { return clone(installScript) }

// UninstallScript sweeps and removes everything InstallScript put in place.
func UninstallScript() []byte { return clone(uninstallScript) }

// SHA256 is the hex checksum of Script. A server's guard must match it: a
// different file was either changed or installed by another version.
func SHA256() string {
	sum := sha256.Sum256(script)
	return hex.EncodeToString(sum[:])
}

func clone(b []byte) []byte { return append([]byte(nil), b...) }
