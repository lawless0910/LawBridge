package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/lawless0910/LawOps/internal/audit"
	"github.com/lawless0910/LawOps/internal/buildinfo"
	"github.com/lawless0910/LawOps/internal/config"
	"github.com/lawless0910/LawOps/internal/desktop"
	"github.com/lawless0910/LawOps/internal/firewall"
	"github.com/lawless0910/LawOps/internal/netcfg"
	"github.com/lawless0910/LawOps/internal/sshx"
	"github.com/lawless0910/LawOps/internal/store"
	"github.com/lawless0910/LawOps/internal/sysinfo"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App is bound to the webview: its exported methods are callable from JS as
// window.go.main.App.<Method>. It only adapts desktop.Manager.
type App struct {
	ctx     context.Context
	paths   appPaths
	store   *store.Store
	scripts *store.Scripts
	tunnels *store.Tunnels
	mgr     *desktop.Manager
	audit   *audit.Writer // nil when the log could not be opened
	upd     updater
}

func newApp(p appPaths) *App {
	return &App{paths: p, store: store.New(p.Sessions), scripts: store.NewScripts(p.Scripts), tunnels: store.NewTunnels(p.Tunnels)}
}

type wailsEmitter struct{ ctx context.Context }

func (e wailsEmitter) Emit(name string, args ...any) { runtime.EventsEmit(e.ctx, name, args...) }

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	var sink audit.Sink = audit.Discard
	if w, err := audit.Open(a.paths.Audit, 0, 0); err == nil {
		a.audit, sink = w, w
	} else {
		logError(a.paths, err)
	}
	a.mgr = desktop.NewManager(desktop.Options{
		Emitter:       wailsEmitter{ctx},
		Store:         a.store,
		HostKeys:      sshx.NewHostKeys(a.paths.KnownHosts, a.paths.UserKnownHosts),
		KeyDir:        a.paths.KeyDir,
		SSHConfig:     a.paths.SSHConfig,
		UseAgent:      true,
		ClientVersion: buildinfo.SSHVersion,
		Uplink: &desktop.UplinkOptions{
			Config: a.loadConfig,
			Audit:  sink,
		},
	})
}

// loadConfig reads config.yaml, writing the defaults there first so the
// person finds a file to edit in the data folder.
func (a *App) loadConfig() (*config.Config, error) {
	if _, err := os.Stat(a.paths.Config); errors.Is(err, fs.ErrNotExist) {
		_ = config.WriteDefault(a.paths.Config)
	}
	return config.Load(a.paths.Config)
}

func (a *App) beforeClose(ctx context.Context) (prevent bool) {
	if a.upd.quitting.Load() {
		return false // updating: the person already agreed to close
	}
	n := a.mgr.Active()
	if n == 0 {
		return false
	}
	msg := fmt.Sprintf("Đang có %d phiên SSH mở. Thoát sẽ đóng tất cả các phiên.", n)
	if k := a.mgr.InternetActive(); k > 0 {
		msg += fmt.Sprintf(" %d server đang dùng Internet qua máy này sẽ được tắt và trả về như cũ.", k)
	}
	res, err := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
		Type:    runtime.QuestionDialog,
		Title:   "Thoát LawOps?",
		Message: msg,
	})
	if err != nil {
		return false
	}
	return res != "Yes" && res != "Ok"
}

// shutdown ends every tab; internet sessions are stopped first, so the
// guards put their servers back before the connections close.
func (a *App) shutdown(context.Context) {
	a.mgr.CloseAll()
	if a.audit != nil {
		a.audit.Close()
	}
}

// AppInfo describes the installation for the UI.
type AppInfo struct {
	Version    string `json:"version"`
	ConfigDir  string `json:"config_dir"`
	KnownHosts string `json:"known_hosts"`
	Sessions   string `json:"sessions"`
}

// Info returns version and file locations.
func (a *App) Info() AppInfo {
	return AppInfo{
		Version:    buildinfo.Version,
		ConfigDir:  a.paths.Dir,
		KnownHosts: a.paths.KnownHosts,
		Sessions:   a.paths.Sessions,
	}
}

// ListSessions returns the saved servers.
func (a *App) ListSessions() ([]store.Session, error) { return a.store.List() }

// SaveSession creates or updates a saved server.
func (a *App) SaveSession(s store.Session) (store.Session, error) { return a.store.Save(s) }

// DeleteSession removes a saved server and its saved tunnels.
func (a *App) DeleteSession(id string) error {
	if err := a.store.Delete(id); err != nil {
		return err
	}
	return a.tunnels.DeleteSession(id)
}

// Connect opens a terminal tab.
func (a *App) Connect(req desktop.ConnectRequest) (desktop.TabState, error) {
	return a.mgr.Connect(req)
}

// Reconnect restarts a closed tab.
func (a *App) Reconnect(id string, cols, rows int) error { return a.mgr.Reconnect(id, cols, rows) }

// Retarget changes where a tab connects to and connects it again.
func (a *App) Retarget(id string, req desktop.ConnectRequest) (desktop.TabState, error) {
	return a.mgr.Retarget(id, req)
}

// Write sends typed text to a tab.
func (a *App) Write(id, data string) error { return a.mgr.Write(id, data) }

// WriteBinary sends raw bytes (base64) to a tab, for xterm.js binary input
// such as some mouse reports.
func (a *App) WriteBinary(id, b64 string) error {
	b, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return err
	}
	return a.mgr.Write(id, string(b))
}

// Resize forwards a terminal size change.
func (a *App) Resize(id string, cols, rows int) error { return a.mgr.Resize(id, cols, rows) }

// Ack reports rendered output bytes (flow control).
func (a *App) Ack(id string, n int) { a.mgr.Ack(id, n) }

// CloseTab closes a tab and its connection.
func (a *App) CloseTab(id string) error { return a.mgr.Close(id) }

// InternetOn gives the tab's server internet access through this computer.
func (a *App) InternetOn(id string) error { return a.mgr.InternetOn(id) }

// InternetOff ends it; the server goes back to how it was.
func (a *App) InternetOff(id string) error { return a.mgr.InternetOff(id) }

// UninstallGuard removes proxy-guard from the tab's server.
func (a *App) UninstallGuard(id string) error { return a.mgr.UninstallGuard(id) }

// AnswerPrompt answers a host key, password or passphrase prompt.
func (a *App) AnswerPrompt(id string, ok bool, values []string) error {
	return a.mgr.AnswerPrompt(id, ok, values)
}

// PickKeyFile lets the person choose a private key file.
func (a *App) PickKeyFile() (string, error) {
	opts := runtime.OpenDialogOptions{Title: "Chọn SSH private key", ShowHiddenFiles: true}
	if st, err := os.Stat(a.paths.KeyDir); err == nil && st.IsDir() {
		opts.DefaultDirectory = a.paths.KeyDir
	}
	return runtime.OpenFileDialog(a.ctx, opts)
}

// OpenConfigDir shows LawOps's data folder (sessions, known_hosts).
func (a *App) OpenConfigDir() error {
	if err := os.MkdirAll(a.paths.Dir, 0o700); err != nil {
		return err
	}
	return openFolder(a.paths.Dir)
}

// File browser (SFTP on the tab's connection); see desktop/files.go.

// ListDir lists a remote folder; "" is the home folder.
func (a *App) ListDir(id, dir string) (desktop.DirListing, error) { return a.mgr.ListDir(id, dir) }

// FilesSudo reopens the file browser of a tab as root, through sudo.
func (a *App) FilesSudo(id string) error { return a.mgr.FilesSudo(id) }

// FilesUser goes back to browsing files as the login user.
func (a *App) FilesUser(id string) error { return a.mgr.FilesUser(id) }

// NetOpen opens the network tool on a tab (sudo password asked if needed).
func (a *App) NetOpen(id string) (netcfg.Info, error) { return a.mgr.NetOpen(id) }

// NetPreview shows what applying want would change.
func (a *App) NetPreview(id string, want []netcfg.Iface) (desktop.NetPreview, error) {
	return a.mgr.NetPreview(id, want)
}

// NetApply applies want, if the configuration is still at version.
func (a *App) NetApply(id string, want []netcfg.Iface, version string) (desktop.NetResult, error) {
	return a.mgr.NetApply(id, want, version)
}

// NetClose closes the network tool.
func (a *App) NetClose(id string) { a.mgr.NetClose(id) }

// Health reads the server's state at a glance (no sudo).
func (a *App) Health(id string) (sysinfo.Health, error) { return a.mgr.Health(id) }

// SvcOpen opens the services tool (sudo password asked if needed).
func (a *App) SvcOpen(id string) (sysinfo.ServiceList, error) { return a.mgr.SvcOpen(id) }

// SvcDetail shows one service.
func (a *App) SvcDetail(id, unit string) (sysinfo.Detail, error) { return a.mgr.SvcDetail(id, unit) }

// SvcLog reads a service's journal.
func (a *App) SvcLog(id string, q sysinfo.LogQuery) (sysinfo.Log, error) { return a.mgr.SvcLog(id, q) }

// SvcAction starts, stops, restarts, reloads, enables or disables a service.
func (a *App) SvcAction(id, action, unit string) (desktop.SvcResult, error) {
	return a.mgr.SvcAction(id, action, unit)
}

// SvcClose closes the services tool.
func (a *App) SvcClose(id string) { a.mgr.SvcClose(id) }

// RunStart runs a command or script on several tabs' servers.
func (a *App) RunStart(req desktop.RunRequest) (desktop.RunStarted, error) {
	return a.mgr.RunStart(req)
}

// NetCheckStart runs a network check from a tab's server.
func (a *App) NetCheckStart(id string, c sysinfo.NetCheck, sudo bool) (desktop.RunStarted, error) {
	return a.mgr.NetCheckStart(id, c, sudo)
}

// RunStop stops a run.
func (a *App) RunStop(id string) { a.mgr.RunStop(id) }

// ListScripts returns the saved scripts.
func (a *App) ListScripts() ([]store.Script, error) { return a.scripts.List() }

// SaveScript saves a script.
func (a *App) SaveScript(s store.Script) (store.Script, error) { return a.scripts.Save(s) }

// DeleteScript removes a saved script.
func (a *App) DeleteScript(id string) error { return a.scripts.Delete(id) }

// ListTunnels returns a saved server's saved tunnels.
func (a *App) ListTunnels(sessionID string) ([]store.Tunnel, error) { return a.tunnels.List(sessionID) }

// SaveTunnel creates or updates a saved tunnel.
func (a *App) SaveTunnel(t store.Tunnel) (store.Tunnel, error) { return a.tunnels.Save(t) }

// DeleteTunnel removes a saved tunnel.
func (a *App) DeleteTunnel(id string) error { return a.tunnels.Delete(id) }

// TunnelStart starts a tunnel on a tab's connection (127.0.0.1 only).
func (a *App) TunnelStart(id string, s desktop.TunnelSpec) (desktop.TunnelInfo, error) {
	return a.mgr.TunnelStart(id, s)
}

// TunnelStop stops a running tunnel.
func (a *App) TunnelStop(id, tunnelID string) error { return a.mgr.TunnelStop(id, tunnelID) }

// TunnelList lists a tab's running tunnels.
func (a *App) TunnelList(id string) ([]desktop.TunnelInfo, error) { return a.mgr.TunnelList(id) }

// DiskOpen opens the disk tool and reads the layout.
func (a *App) DiskOpen(id string) (sysinfo.DiskLayout, error) { return a.mgr.DiskOpen(id) }

// DiskRescan rereads a disk's size ("" looks for new disks).
func (a *App) DiskRescan(id, name string) (sysinfo.DiskLayout, error) {
	return a.mgr.DiskRescan(id, name)
}

// DiskPlan works out growing a device by addMiB (0: as far as it goes).
func (a *App) DiskPlan(id, target string, addMiB int64) (sysinfo.GrowPlan, error) {
	return a.mgr.DiskPlan(id, target, addMiB)
}

// DiskStep runs one step of the plan DiskPlan last gave.
func (a *App) DiskStep(id, planID string, i int) (desktop.DiskStepResult, error) {
	return a.mgr.DiskStep(id, planID, i)
}

// DiskClose closes the disk tool.
func (a *App) DiskClose(id string) { a.mgr.DiskClose(id) }

// TimeOpen opens the hostname and time tool.
func (a *App) TimeOpen(id string) (desktop.TimeInfo, error) { return a.mgr.TimeOpen(id) }

// TimeAction makes one hostname or time change and reads the state again.
func (a *App) TimeAction(id string, c desktop.TimeChange) (desktop.TimeResult, error) {
	return a.mgr.TimeAction(id, c)
}

// TimeClose closes the hostname and time tool.
func (a *App) TimeClose(id string) { a.mgr.TimeClose(id) }

// UsersOpen opens the users and SSH keys tool.
func (a *App) UsersOpen(id string) (sysinfo.Users, error) { return a.mgr.UsersOpen(id) }

// UsersAction makes one change to an account and reads them again.
func (a *App) UsersAction(id string, c desktop.UserChange) (desktop.UserResult, error) {
	return a.mgr.UsersAction(id, c)
}

// UsersClose closes the users and SSH keys tool.
func (a *App) UsersClose(id string) { a.mgr.UsersClose(id) }

// FwOpen opens the firewall tool and reads the firewall.
func (a *App) FwOpen(id string) (desktop.FwView, error) { return a.mgr.FwOpen(id) }

// FwPlan works out a change, shown before it runs.
func (a *App) FwPlan(id string, c firewall.Change) (desktop.FwPlan, error) {
	return a.mgr.FwPlan(id, c)
}

// FwApply runs the plan FwPlan last gave, under a rollback.
func (a *App) FwApply(id, planID string) (desktop.FwApplied, error) {
	return a.mgr.FwApply(id, planID)
}

// FwKeep confirms the change waiting for it.
func (a *App) FwKeep(id string) (desktop.FwKept, error) { return a.mgr.FwKeep(id) }

// FwRevert undoes the change waiting for confirmation now.
func (a *App) FwRevert(id string) (desktop.FwKept, error) { return a.mgr.FwRevert(id) }

// FwClose closes the firewall tool.
func (a *App) FwClose(id string) { a.mgr.FwClose(id) }

// SaveText asks where to save text, such as a log, and writes it there.
// It returns the path, or "" when the person cancelled.
func (a *App) SaveText(name, text string) (string, error) {
	opts := runtime.SaveDialogOptions{Title: "Lưu file…", DefaultFilename: filepath.Base(name), CanCreateDirectories: true}
	if home, err := os.UserHomeDir(); err == nil {
		opts.DefaultDirectory = filepath.Join(home, "Downloads")
	}
	p, err := runtime.SaveFileDialog(a.ctx, opts)
	if err != nil || p == "" {
		return "", err
	}
	return p, os.WriteFile(p, []byte(text), 0o600)
}

// MakeDir creates a remote folder.
func (a *App) MakeDir(id, p string) error { return a.mgr.MakeDir(id, p) }

// NewFile creates an empty remote file.
func (a *App) NewFile(id, p string) error { return a.mgr.NewFile(id, p) }

// RenameFile renames a remote file or folder.
func (a *App) RenameFile(id, from, to string) error { return a.mgr.Rename(id, from, to) }

// DeleteFiles removes remote files and folders.
func (a *App) DeleteFiles(id string, paths []string) error { return a.mgr.Delete(id, paths) }

// UploadConflicts names the local items already present in remote dir.
func (a *App) UploadConflicts(id string, local []string, dir string) ([]string, error) {
	return a.mgr.UploadConflicts(id, local, dir)
}

// Upload copies local files and folders into remote dir.
func (a *App) Upload(id string, local []string, dir string) (desktop.Transfer, error) {
	return a.mgr.Upload(id, local, dir)
}

// Download copies remote files and folders into local dir.
func (a *App) Download(id string, remote []string, dir string) (desktop.Transfer, error) {
	return a.mgr.Download(id, remote, dir)
}

// CancelTransfer stops an upload or download.
func (a *App) CancelTransfer(id string) { a.mgr.CancelTransfer(id) }

// PickUploadFiles lets the person choose local files to upload.
func (a *App) PickUploadFiles() ([]string, error) {
	return runtime.OpenMultipleFilesDialog(a.ctx, runtime.OpenDialogOptions{Title: "Chọn file để tải lên server", ShowHiddenFiles: true})
}

// PickUploadFolder lets the person choose a local folder to upload.
func (a *App) PickUploadFolder() (string, error) {
	return runtime.OpenDirectoryDialog(a.ctx, runtime.OpenDialogOptions{Title: "Chọn thư mục để tải lên server"})
}

// PickDownloadDir lets the person choose where downloads go, starting
// from the last folder used or Downloads.
func (a *App) PickDownloadDir(last string) (string, error) {
	opts := runtime.OpenDialogOptions{Title: "Lưu file tải về vào thư mục…", CanCreateDirectories: true}
	if st, err := os.Stat(last); last != "" && err == nil && st.IsDir() {
		opts.DefaultDirectory = last
	} else if home, err := os.UserHomeDir(); err == nil {
		opts.DefaultDirectory = filepath.Join(home, "Downloads")
	}
	return runtime.OpenDirectoryDialog(a.ctx, opts)
}

// OpenLocalFolder shows a local folder, e.g. where a download went. Only
// folders: explorer.exe would run a program it is given.
func (a *App) OpenLocalFolder(dir string) error {
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return fmt.Errorf("%s is not a folder", dir)
	}
	return openFolder(dir)
}
