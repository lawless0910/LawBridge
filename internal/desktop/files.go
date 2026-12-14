package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

// The file browser: SFTP on the tab's own SSH connection, as the user the
// tab logged in as.

// EventTransfer reports an upload or download (Transfer) as it goes.
const EventTransfer = "files:transfer"

// FileEntry is one item of a remote folder.
type FileEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`  // a folder, or a link to one
	Link  bool   `json:"link"` // a symbolic link
	Size  int64  `json:"size"`
	Mode  string `json:"mode"`  // as ls shows it, e.g. -rw-r--r--
	MTime int64  `json:"mtime"` // unix ms
}

// DirListing is a remote folder and what it holds.
type DirListing struct {
	Path    string      `json:"path"` // absolute, without .. or links in it
	Entries []FileEntry `json:"entries"`
	Root    bool        `json:"root"` // listed as root through sudo
}

// Transfer is an upload or download as the UI shows it.
type Transfer struct {
	ID      string `json:"id"`
	TabID   string `json:"tab_id"`
	Kind    string `json:"kind"` // upload, download
	Name    string `json:"name"` // what is being copied, for display
	Dest    string `json:"dest"` // the folder it goes to
	Done    int64  `json:"done"` // bytes
	Total   int64  `json:"total"`
	Files   int    `json:"files"` // files copied so far
	State   string `json:"state"` // running, done, failed, cancelled
	Message string `json:"message,omitempty"`
}

// Transfer states.
const (
	XferRunning   = "running"
	XferDone      = "done"
	XferFailed    = "failed"
	XferCancelled = "cancelled"
)

type transfer struct {
	m      *Manager
	ctx    context.Context
	cancel context.CancelFunc

	mu   sync.Mutex
	st   Transfer
	sent time.Time
}

// files returns the tab's SFTP client, opening one on the current
// connection if needed.
func (t *tab) files() (*sftp.Client, error) {
	s, _, err := t.filesAs()
	return s, err
}

// filesAs is files, also reporting whether the client runs as root.
func (t *tab) filesAs() (*sftp.Client, bool, error) {
	t.mu.Lock()
	c := t.client
	t.mu.Unlock()
	if c == nil {
		return nil, false, errNoTab
	}
	t.sftpMu.Lock()
	defer t.sftpMu.Unlock()
	if t.sftp != nil && t.sftpOf == c {
		return t.sftp, t.sftpRoot, nil
	}
	t.dropFiles() // from a connection that is gone
	s, err := sftp.NewClient(c.Client, sftp.UseConcurrentWrites(true))
	if err != nil {
		return nil, false, fmt.Errorf("server không mở được SFTP (cần dòng \"Subsystem sftp\" trong /etc/ssh/sshd_config): %v", err)
	}
	t.sftp, t.sftpOf, t.sftpRoot, t.sftpStop = s, c, false, func() { s.Close() }
	return s, false, nil
}

// dropFiles closes the SFTP client; sftpMu is held.
func (t *tab) dropFiles() {
	if t.sftpStop != nil {
		t.sftpStop()
	}
	t.sftp, t.sftpOf, t.sftpRoot, t.sftpStop = nil, nil, false, nil
}

func (m *Manager) files(id string) (*sftp.Client, error) {
	t, err := m.get(id)
	if err != nil {
		return nil, err
	}
	return t.files()
}

// ListDir lists a remote folder; "" is the home folder.
func (m *Manager) ListDir(id, dir string) (DirListing, error) {
	t, err := m.get(id)
	if err != nil {
		return DirListing{}, err
	}
	c, root, err := t.filesAs()
	if err != nil {
		return DirListing{}, err
	}
	if dir == "" {
		dir = "."
	}
	abs, err := c.RealPath(dir)
	if err != nil {
		return DirListing{}, fileErr("mở", dir, err)
	}
	infos, err := c.ReadDir(abs)
	if err != nil {
		return DirListing{}, fileErr("mở", abs, err)
	}
	out := DirListing{Path: abs, Root: root, Entries: make([]FileEntry, 0, len(infos))}
	for _, fi := range infos {
		e := FileEntry{
			Name:  fi.Name(),
			Dir:   fi.IsDir(),
			Link:  fi.Mode()&fs.ModeSymlink != 0,
			Size:  fi.Size(),
			Mode:  lsMode(fi.Mode()),
			MTime: fi.ModTime().UnixMilli(),
		}
		if e.Link {
			if st, err := c.Stat(path.Join(abs, e.Name)); err == nil {
				e.Dir = st.IsDir()
			}
		}
		out.Entries = append(out.Entries, e)
	}
	slices.SortFunc(out.Entries, func(a, b FileEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

// lsMode is the mode as ls -l shows it: Go prints links as L and the
// set-id bits apart.
func lsMode(m fs.FileMode) string {
	s := []byte(m.Perm().String()) // -rwxrwxrwx
	switch {
	case m.IsDir():
		s[0] = 'd'
	case m&fs.ModeSymlink != 0:
		s[0] = 'l'
	case m&fs.ModeNamedPipe != 0:
		s[0] = 'p'
	case m&fs.ModeSocket != 0:
		s[0] = 's'
	case m&fs.ModeCharDevice != 0:
		s[0] = 'c'
	case m&fs.ModeDevice != 0:
		s[0] = 'b'
	}
	return string(s)
}

// MakeDir creates a remote folder.
func (m *Manager) MakeDir(id, p string) error {
	c, err := m.files(id)
	if err != nil {
		return err
	}
	if err := c.Mkdir(p); err != nil {
		return fileErr("tạo thư mục", p, err)
	}
	return nil
}

// NewFile creates an empty remote file; it must not exist yet.
func (m *Manager) NewFile(id, p string) error {
	c, err := m.files(id)
	if err != nil {
		return err
	}
	f, err := c.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return fileErr("tạo file", p, err)
	}
	return f.Close()
}

// Rename renames or moves a remote file or folder; the target must not
// exist.
func (m *Manager) Rename(id, from, to string) error {
	c, err := m.files(id)
	if err != nil {
		return err
	}
	if _, err := c.Lstat(to); err == nil {
		return fmt.Errorf("%s đã có", to)
	}
	if err := c.Rename(from, to); err != nil {
		return fileErr("đổi tên", from, err)
	}
	return nil
}

// Delete removes remote files and folders, folders with what they hold.
// Links are removed, not followed.
func (m *Manager) Delete(id string, paths []string) error {
	c, err := m.files(id)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := removeAll(c, p); err != nil {
			return err
		}
	}
	return nil
}

func removeAll(c *sftp.Client, p string) error {
	if p == "" || p == "/" || path.Clean(p) == "/" {
		return errors.New("không xoá thư mục gốc /")
	}
	fi, err := c.Lstat(p)
	if err != nil {
		return fileErr("xoá", p, err)
	}
	if fi.IsDir() {
		infos, err := c.ReadDir(p)
		if err != nil {
			return fileErr("xoá", p, err)
		}
		for _, x := range infos {
			if err := removeAll(c, path.Join(p, x.Name())); err != nil {
				return err
			}
		}
		if err := c.RemoveDirectory(p); err != nil {
			return fileErr("xoá", p, err)
		}
		return nil
	}
	if err := c.Remove(p); err != nil {
		return fileErr("xoá", p, err)
	}
	return nil
}

// UploadConflicts names the local files and folders that already exist
// in remote folder dir, so the UI can ask before Upload overwrites them.
func (m *Manager) UploadConflicts(id string, local []string, dir string) ([]string, error) {
	c, err := m.files(id)
	if err != nil {
		return nil, err
	}
	var have []string
	for _, l := range local {
		name := filepath.Base(l)
		if _, err := c.Lstat(path.Join(dir, name)); err == nil {
			have = append(have, name)
		}
	}
	return have, nil
}

// Upload copies local files and folders into remote folder dir, replacing
// files of the same name. It returns at once; EventTransfer reports.
func (m *Manager) Upload(id string, local []string, dir string) (Transfer, error) {
	c, err := m.files(id)
	if err != nil {
		return Transfer{}, err
	}
	if len(local) == 0 {
		return Transfer{}, errors.New("chưa chọn file nào")
	}
	x := m.newTransfer(id, "upload", local, dir)
	go x.run(func(ctx context.Context) error {
		var total int64
		for _, l := range local {
			n, err := localSize(l)
			if err != nil {
				return fmt.Errorf("không đọc được %s: %v", l, err)
			}
			total += n
		}
		x.update(func(s *Transfer) { s.Total = total })
		for _, l := range local {
			if err := x.upload(ctx, c, l, path.Join(dir, filepath.Base(l))); err != nil {
				return err
			}
		}
		return nil
	})
	return x.snapshot(), nil
}

func localSize(p string) (int64, error) {
	var n int64
	err := filepath.WalkDir(p, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			fi, err := d.Info()
			if err != nil {
				return err
			}
			n += fi.Size()
		}
		return nil
	})
	return n, err
}

func (x *transfer) upload(ctx context.Context, c *sftp.Client, local, remote string) error {
	fi, err := os.Lstat(local)
	if err != nil {
		return fmt.Errorf("không đọc được %s: %v", local, err)
	}
	switch {
	case fi.IsDir():
		if st, err := c.Stat(remote); err != nil || !st.IsDir() {
			if err := c.Mkdir(remote); err != nil {
				return fileErr("tạo thư mục", remote, err)
			}
		}
		ents, err := os.ReadDir(local)
		if err != nil {
			return fmt.Errorf("không đọc được %s: %v", local, err)
		}
		for _, e := range ents {
			if err := x.upload(ctx, c, filepath.Join(local, e.Name()), path.Join(remote, e.Name())); err != nil {
				return err
			}
		}
		return nil
	case !fi.Mode().IsRegular():
		return nil // links, devices: skipped
	}
	src, err := os.Open(local)
	if err != nil {
		return fmt.Errorf("không đọc được %s: %v", local, err)
	}
	defer src.Close()
	dst, err := c.OpenFile(remote, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fileErr("ghi", remote, err)
	}
	_, err = dst.ReadFromWithConcurrency(&progress{ctx: ctx, r: src, x: x}, 0)
	if cerr := dst.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		if ctx.Err() != nil {
			c.Remove(remote) // a cut-off copy is worse than none
			return ctx.Err()
		}
		return fileErr("ghi", remote, err)
	}
	x.update(func(s *Transfer) { s.Files++ })
	return nil
}

// Download copies remote files and folders into local folder dir. A name
// already taken there gets " (1)", " (2)"... added, as browsers do. It
// returns at once; EventTransfer reports.
func (m *Manager) Download(id string, remote []string, dir string) (Transfer, error) {
	c, err := m.files(id)
	if err != nil {
		return Transfer{}, err
	}
	if len(remote) == 0 {
		return Transfer{}, errors.New("chưa chọn file nào")
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return Transfer{}, fmt.Errorf("thư mục %s không dùng được", dir)
	}
	x := m.newTransfer(id, "download", remote, dir)
	go x.run(func(ctx context.Context) error {
		var total int64
		for _, r := range remote {
			n, err := remoteSize(c, r)
			if err != nil {
				return err
			}
			total += n
		}
		x.update(func(s *Transfer) { s.Total = total })
		for _, r := range remote {
			if err := x.download(ctx, c, r, freeName(filepath.Join(dir, path.Base(r)))); err != nil {
				return err
			}
		}
		return nil
	})
	return x.snapshot(), nil
}

func remoteSize(c *sftp.Client, p string) (int64, error) {
	var n int64
	w := c.Walk(p)
	for w.Step() {
		if err := w.Err(); err != nil {
			return 0, fileErr("đọc", w.Path(), err)
		}
		if w.Stat().Mode().IsRegular() {
			n += w.Stat().Size()
		}
	}
	return n, nil
}

func (x *transfer) download(ctx context.Context, c *sftp.Client, remote, local string) error {
	fi, err := c.Lstat(remote)
	if err != nil {
		return fileErr("đọc", remote, err)
	}
	switch {
	case fi.IsDir():
		if err := os.MkdirAll(local, 0o755); err != nil {
			return fmt.Errorf("không tạo được %s: %v", local, err)
		}
		infos, err := c.ReadDir(remote)
		if err != nil {
			return fileErr("đọc", remote, err)
		}
		for _, e := range infos {
			if err := x.download(ctx, c, path.Join(remote, e.Name()), filepath.Join(local, safeName(e.Name()))); err != nil {
				return err
			}
		}
		return nil
	case !fi.Mode().IsRegular():
		return nil // links, devices: skipped
	}
	src, err := c.Open(remote)
	if err != nil {
		return fileErr("đọc", remote, err)
	}
	defer src.Close()
	dst, err := os.OpenFile(local, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return fmt.Errorf("không ghi được %s: %v", local, err)
	}
	_, err = src.WriteTo(&progress{ctx: ctx, w: dst, x: x})
	if cerr := dst.Close(); err == nil && cerr != nil {
		err = cerr
	}
	if err != nil {
		os.Remove(local)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fileErr("đọc", remote, err)
	}
	x.update(func(s *Transfer) { s.Files++ })
	return nil
}

// safeName makes a remote name usable on Windows, where \ : * ? " < > |
// are not allowed in names.
func safeName(n string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\:*?"<>|`, r) || r < ' ' {
			return '_'
		}
		return r
	}, n)
}

// freeName returns p, or p with " (n)" before its extension if p is taken.
func freeName(p string) string {
	dir, base := filepath.Split(p)
	base = safeName(base)
	p = filepath.Join(dir, base)
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return p
	}
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 1; ; i++ {
		q := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
		if _, err := os.Lstat(q); errors.Is(err, fs.ErrNotExist) {
			return q
		}
	}
}

// CancelTransfer stops an upload or download; a file cut off midway is
// removed.
func (m *Manager) CancelTransfer(xid string) {
	m.xmu.Lock()
	x := m.transfers[xid]
	m.xmu.Unlock()
	if x != nil {
		x.cancel()
	}
}

func (m *Manager) newTransfer(tabID, kind string, items []string, dest string) *transfer {
	name := baseName(items[0])
	if len(items) > 1 {
		name = fmt.Sprintf("%s và %d mục khác", name, len(items)-1)
	}
	ctx, cancel := context.WithCancel(context.Background())
	x := &transfer{m: m, cancel: cancel, st: Transfer{
		ID: newID(), TabID: tabID, Kind: kind, Name: name, Dest: dest, State: XferRunning,
	}}
	x.ctx = ctx
	m.xmu.Lock()
	m.transfers[x.st.ID] = x
	m.xmu.Unlock()
	return x
}

func baseName(p string) string {
	p = strings.TrimRight(p, `/\`)
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

func (x *transfer) run(f func(ctx context.Context) error) {
	defer x.cancel()
	err := f(x.ctx)
	x.update(func(s *Transfer) {
		switch {
		case err == nil:
			s.State = XferDone
		case errors.Is(err, context.Canceled):
			s.State, s.Message = XferCancelled, "Đã huỷ"
		default:
			s.State, s.Message = XferFailed, err.Error()
		}
	})
	x.m.xmu.Lock()
	delete(x.m.transfers, x.st.ID)
	x.m.xmu.Unlock()
}

func (x *transfer) snapshot() Transfer {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.st
}

// update changes the transfer and tells the UI; byte counts at most every
// 150ms.
func (x *transfer) update(f func(*Transfer)) { x.change(f, true) }

func (x *transfer) change(f func(*Transfer), always bool) {
	x.mu.Lock()
	f(&x.st)
	now := time.Now()
	if !always && now.Sub(x.sent) < 150*time.Millisecond {
		x.mu.Unlock()
		return
	}
	x.sent = now
	st := x.st
	x.mu.Unlock()
	x.m.opts.Emitter.Emit(EventTransfer, st)
}

// progress counts the bytes of a copy and stops it when ctx ends.
type progress struct {
	ctx context.Context
	r   io.Reader
	w   io.Writer
	x   *transfer
}

func (p *progress) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.r.Read(b)
	p.add(n)
	return n, err
}

func (p *progress) Write(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.w.Write(b)
	p.add(n)
	return n, err
}

func (p *progress) add(n int) {
	if n > 0 {
		p.x.change(func(s *Transfer) { s.Done += int64(n) }, false)
	}
}

// fileErr words an SFTP error in Vietnamese.
func fileErr(what, p string, err error) error {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("không có quyền %s %s", what, p)
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s không tồn tại", p)
	case errors.Is(err, fs.ErrExist):
		return fmt.Errorf("%s đã có", p)
	}
	return fmt.Errorf("không %s được %s: %v", what, p, err)
}
