// Package buildinfo holds values stamped in at build time.
package buildinfo

import "strings"

// Version is the release version, set with
// -ldflags "-X github.com/lawless0910/LawBridge/internal/buildinfo.Version=v0.1.0".
var Version = "dev"

// SSHVersion is the SSH identification string for version v. RFC 4253
// forbids spaces and '-' in the software version.
func SSHVersion(v string) string {
	v = strings.Map(func(r rune) rune {
		if r <= ' ' || r > '~' || r == '-' {
			return '_'
		}
		return r
	}, v)
	return "SSH-2.0-LawBridge_" + v
}
