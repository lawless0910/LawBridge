// Package buildinfo holds values stamped in at build time.
package buildinfo

// Version is the release version, set with
// -ldflags "-X github.com/lawless0910/LawBridge/internal/buildinfo.Version=v0.1.0".
var Version = "dev"

// SSHVersion is the SSH identification string sent to servers: the one
// every Go SSH client sends, so it names neither this app nor its version
// (servers may log it).
const SSHVersion = "SSH-2.0-Go"
