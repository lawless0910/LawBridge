//go:build windows

package sshx

import (
	"io"
	"net"
	"os"
	"strings"
)

// defaultAgentPipe is the Windows OpenSSH agent (service "ssh-agent").
const defaultAgentPipe = `\\.\pipe\openssh-ssh-agent`

// dialAgent connects to ssh-agent: path, else SSH_AUTH_SOCK, else the
// Windows OpenSSH agent pipe. Named pipes are opened as files; anything else
// is treated as an AF_UNIX socket path.
func dialAgent(path string) (io.ReadWriteCloser, error) {
	if path == "" {
		path = os.Getenv("SSH_AUTH_SOCK")
	}
	if path == "" {
		path = defaultAgentPipe
	}
	if strings.HasPrefix(path, `\\.\pipe\`) {
		return os.OpenFile(path, os.O_RDWR, 0)
	}
	return net.Dial("unix", path)
}
