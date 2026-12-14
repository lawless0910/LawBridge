package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/lawless0910/LawBridge/internal/uplink"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// The file browser as root: the server's own sftp-server, started through
// sudo on the tab's connection. sudo asks for the password only when it
// needs one; it is typed into a prompt and not kept. The tab stays root
// until FilesUser or a reconnect.

// Markers on the session's stderr. Plain words: sudo logs the command.
const (
	sudoFilesPrompt = "SUDO-PASSWORD:"
	sftpReady       = "SFTP-READY"
	sftpNotFound    = "SFTP-NOT-FOUND"
)

// sftpServerCmd finds sftp-server where Debian/Ubuntu, RHEL and others
// put it, says when it is about to run (so the password has been read and
// what follows on stdin is SFTP), and runs it.
const sftpServerCmd = `LC_ALL=C sudo -S -p ` + sudoFilesPrompt + ` sh -c 'for p in /usr/lib/openssh/sftp-server /usr/libexec/openssh/sftp-server /usr/lib/ssh/sftp-server /usr/libexec/sftp-server /usr/lib/sftp-server; do if [ -x "$p" ]; then echo ` + sftpReady + ` >&2; exec "$p"; fi; done; echo ` + sftpNotFound + ` >&2; exit 127'`

var errSudoCancelled = errors.New("đã huỷ")

// FilesSudo switches the tab's file browser to root through sudo, asking
// for the sudo password if sudo wants one.
func (m *Manager) FilesSudo(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.mu.Lock()
	c := t.client
	t.mu.Unlock()
	if c == nil {
		return errNoTab
	}
	t.sftpMu.Lock()
	defer t.sftpMu.Unlock()
	if t.sftp != nil && t.sftpOf == c && t.sftpRoot {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	s, stop, err := rootSFTP(ctx, c.Client, t.sudoPassword(ctx, "Mở bằng quyền root"))
	if err != nil {
		return err
	}
	t.dropFiles()
	t.sftp, t.sftpOf, t.sftpRoot, t.sftpStop = s, c, true, stop
	return nil
}

// FilesUser takes the tab's file browser back to the login user.
func (m *Manager) FilesUser(id string) error {
	t, err := m.get(id)
	if err != nil {
		return err
	}
	t.sftpMu.Lock()
	defer t.sftpMu.Unlock()
	if t.sftpRoot {
		t.dropFiles()
	}
	return nil
}

// rootSFTP starts sftp-server through sudo on c and returns a client
// for it, and a function that closes both.
func rootSFTP(ctx context.Context, c *ssh.Client, password uplink.PasswordFunc) (*sftp.Client, func(), error) {
	sess, err := c.NewSession()
	if err != nil {
		return nil, nil, err
	}
	stdin, err1 := sess.StdinPipe()
	stdout, err2 := sess.StdoutPipe()
	stderr, err3 := sess.StderrPipe()
	if err := errors.Join(err1, err2, err3); err != nil {
		sess.Close()
		return nil, nil, err
	}
	if err := sess.Start(sftpServerCmd); err != nil {
		sess.Close()
		return nil, nil, err
	}
	chunks := make(chan []byte, 16)
	go func() {
		defer close(chunks)
		buf := make([]byte, 4096)
		for {
			n, err := stderr.Read(buf)
			if n > 0 {
				chunks <- append([]byte(nil), buf[:n]...)
			}
			if err != nil {
				return
			}
		}
	}()
	fail := func(err error) (*sftp.Client, func(), error) {
		sess.Close()
		go func() {
			for range chunks { // let the reader finish
			}
		}()
		return nil, nil, err
	}

	var out strings.Builder
	asked := 0
	for !strings.Contains(out.String(), sftpReady) {
		select {
		case b, ok := <-chunks:
			if !ok {
				sess.Wait()
				return nil, nil, sudoFilesError(out.String())
			}
			out.Write(b)
			s := out.String()
			if strings.Contains(s, sftpNotFound) {
				return fail(errors.New("không tìm thấy sftp-server trên server"))
			}
			if strings.Count(s, sudoFilesPrompt) > asked {
				pw, ok := password(asked > 0)
				if !ok {
					return fail(errSudoCancelled)
				}
				asked++
				if _, err := io.WriteString(stdin, pw+"\n"); err != nil {
					return fail(err)
				}
			}
		case <-ctx.Done():
			return fail(ctx.Err())
		}
	}
	go func() {
		for range chunks { // sftp-server's own messages
		}
	}()
	client, err := sftp.NewClientPipe(stdout, stdin, sftp.UseConcurrentWrites(true))
	if err != nil {
		sess.Close()
		return nil, nil, fmt.Errorf("không mở được SFTP bằng quyền root: %v", err)
	}
	return client, func() {
		client.Close()
		sess.Close()
	}, nil
}

// sudoFilesError words why sudo did not start sftp-server.
func sudoFilesError(out string) error {
	low := strings.ToLower(out)
	switch {
	case strings.Contains(low, "not in the sudoers") || strings.Contains(low, "is not allowed") ||
		strings.Contains(low, "may not run sudo"):
		return errors.New("user này không được dùng sudo trên server")
	case strings.Contains(low, "incorrect password") || strings.Contains(low, "incorrect authentication"):
		return errors.New("sudo từ chối: nhập sai mật khẩu quá số lần cho phép")
	case strings.Contains(low, "must have a tty") || strings.Contains(low, "requiretty"):
		return errors.New("sudo trên server bắt buộc có terminal (requiretty), không mở file bằng quyền root được")
	case strings.Contains(low, "command not found") && strings.Contains(low, "sudo"):
		return errors.New("server không có sudo")
	}
	msg := strings.TrimSpace(strings.ReplaceAll(out, sudoFilesPrompt, ""))
	if msg == "" {
		msg = "sudo dừng mà không báo lý do"
	}
	return fmt.Errorf("không mở được bằng quyền root: %s", msg)
}
