//go:build !windows

package sshx

import (
	"errors"
	"io"
	"net"
	"os"
)

// dialAgent connects to ssh-agent at path, else SSH_AUTH_SOCK.
func dialAgent(path string) (io.ReadWriteCloser, error) {
	if path == "" {
		path = os.Getenv("SSH_AUTH_SOCK")
	}
	if path == "" {
		return nil, errors.New("SSH_AUTH_SOCK is not set")
	}
	return net.Dial("unix", path)
}
