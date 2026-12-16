package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lawless0910/LawOps/internal/buildinfo"
	"github.com/lawless0910/LawOps/internal/update"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// updater holds the release found by the last check, for UpdateInstall.
type updater struct {
	mu       sync.Mutex
	latest   *update.Release
	busy     bool
	quitting atomic.Bool // set once Setup runs: close without asking
}

// UpdateInfo tells the UI about the latest release.
type UpdateInfo struct {
	Current   string `json:"current"`
	Dev       bool   `json:"dev"`    // not a release build: nothing checked
	Latest    string `json:"latest"` // empty when Dev
	Newer     bool   `json:"newer"`
	Notes     string `json:"notes"`
	Page      string `json:"page"`
	Installed bool   `json:"installed"`  // installed by Setup, not portable
	CanUpdate bool   `json:"can_update"` // Installed and the release has an installer
}

// installed reports whether this exe was installed by Setup (its
// uninstaller sits next to it); a portable copy cannot update itself.
func installed() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	_, err = os.Stat(filepath.Join(filepath.Dir(exe), "unins000.exe"))
	return err == nil
}

// UpdateCheck asks GitHub for the latest release.
func (a *App) UpdateCheck() (UpdateInfo, error) {
	info := UpdateInfo{Current: buildinfo.Version, Installed: installed()}
	if _, ok := update.Parse(buildinfo.Version); !ok {
		info.Dev = true
		return info, nil
	}
	r, err := (&update.Client{}).Latest(a.ctx)
	if err != nil {
		return info, err
	}
	a.upd.mu.Lock()
	a.upd.latest = r
	a.upd.mu.Unlock()
	info.Latest, info.Notes, info.Page = r.Version, r.Notes, r.Page
	info.Newer = update.Newer(r.Version, buildinfo.Version)
	info.CanUpdate = info.Installed && r.Setup.Name != ""
	return info, nil
}

// UpdateInstall downloads the installer of the release found by the last
// check (progress as "update:progress" events: bytes done, total), starts
// it and quits; Setup waits for the app to close, then starts it again.
func (a *App) UpdateInstall() error {
	a.upd.mu.Lock()
	r := a.upd.latest
	if a.upd.busy {
		a.upd.mu.Unlock()
		return errors.New("đang cập nhật")
	}
	a.upd.busy = true
	a.upd.mu.Unlock()
	defer func() {
		a.upd.mu.Lock()
		a.upd.busy = false
		a.upd.mu.Unlock()
	}()
	if r == nil || !update.Newer(r.Version, buildinfo.Version) {
		return errors.New("không có bản mới để cài")
	}
	if !installed() {
		return errors.New("bản portable không tự cập nhật được: hãy tải bản mới về")
	}
	dir := filepath.Join(os.TempDir(), "LawOps-update")
	_ = os.RemoveAll(dir) // installers of earlier updates
	var last time.Time
	setup, err := (&update.Client{}).Download(a.ctx, r, dir, func(done, total int64) {
		if now := time.Now(); now.Sub(last) > 150*time.Millisecond || done == total {
			last = now
			runtime.EventsEmit(a.ctx, "update:progress", done, total)
		}
	})
	if err != nil {
		return err
	}
	cmd := exec.Command(setup, "/SILENT", "/SUPPRESSMSGBOXES", "/NOCANCEL", "/update=1")
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = cmd.Process.Release()
	a.upd.quitting.Store(true)
	go func() {
		time.Sleep(300 * time.Millisecond) // let the UI show that Setup runs
		runtime.Quit(a.ctx)
	}()
	return nil
}

// OpenReleasePage opens a page of this app's GitHub repository in the
// browser (the release notes, or the download page for a portable copy).
func (a *App) OpenReleasePage(url string) error {
	if !strings.HasPrefix(url, "https://github.com/"+update.Repo+"/") {
		url = "https://github.com/" + update.Repo + "/releases/latest"
	}
	runtime.BrowserOpenURL(a.ctx, url)
	return nil
}
