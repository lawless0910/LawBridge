package sshx

import (
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

// Shell is an interactive login shell on a PTY.
type Shell struct {
	session *ssh.Session
	Stdin   io.WriteCloser
	Stdout  io.Reader
	Stderr  io.Reader
}

// OpenShell requests a PTY of the given terminal type and size and starts
// the user's login shell.
func (c *Client) OpenShell(term string, cols, rows int) (*Shell, error) {
	s, err := c.NewSession()
	if err != nil {
		return nil, fmt.Errorf("open session: %w", err)
	}
	stdin, err := s.StdinPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	stdout, err := s.StdoutPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	stderr, err := s.StderrPipe()
	if err != nil {
		s.Close()
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 38400,
		ssh.TTY_OP_OSPEED: 38400,
	}
	if err := s.RequestPty(term, clampDim(rows), clampDim(cols), modes); err != nil {
		s.Close()
		return nil, fmt.Errorf("request pty: %w", err)
	}
	if err := s.Shell(); err != nil {
		s.Close()
		return nil, fmt.Errorf("start shell: %w", err)
	}
	return &Shell{session: s, Stdin: stdin, Stdout: stdout, Stderr: stderr}, nil
}

// Resize tells the server the terminal size changed.
func (s *Shell) Resize(cols, rows int) error {
	return s.session.WindowChange(clampDim(rows), clampDim(cols))
}

// Wait blocks until the shell exits. A non-zero exit status is reported as
// *ssh.ExitError; a dropped connection as *ssh.ExitMissingError or io.EOF.
func (s *Shell) Wait() error { return s.session.Wait() }

// Close closes the session channel.
func (s *Shell) Close() error { return s.session.Close() }

func clampDim(n int) int {
	switch {
	case n < 1:
		return 1
	case n > 1000:
		return 1000
	}
	return n
}
