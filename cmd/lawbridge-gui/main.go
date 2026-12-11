// Command lawbridge-gui is the LawBridge desktop app: a window with saved
// servers and tabbed SSH terminals (Wails + xterm.js).
//
// Build with the Wails production tags, e.g. on Windows:
//
//	go build -tags desktop,production -ldflags "-H windowsgui" -o LawBridge.exe ./cmd/lawbridge-gui
//
// scripts/build.ps1 does this for every target.
package main

//go:generate go run gen_resources.go

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/lawless0910/LawBridge/internal/config"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend
var assets embed.FS

// appPaths are where the app keeps its files.
type appPaths struct {
	Dir            string // %AppData%\lawbridge (or ~/.config/lawbridge)
	Sessions       string
	KnownHosts     string // LawBridge's own known_hosts (written)
	UserKnownHosts string // ~/.ssh/known_hosts (read only)
	KeyDir         string // ~/.ssh
	Config         string // config.yaml: allowlist profiles, session TTL and idle
	Audit          string // audit.jsonl: every internet session and proxy request
}

func defaultPaths() (appPaths, error) {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return appPaths{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return appPaths{}, err
	}
	dir := filepath.Join(cfg, "lawbridge")
	return appPaths{
		Dir:            dir,
		Sessions:       filepath.Join(dir, "sessions.json"),
		KnownHosts:     filepath.Join(dir, "known_hosts"),
		UserKnownHosts: filepath.Join(home, ".ssh", "known_hosts"),
		KeyDir:         filepath.Join(home, ".ssh"),
		Config:         filepath.Join(dir, config.FileName),
		Audit:          filepath.Join(dir, "audit.jsonl"),
	}, nil
}

func main() {
	holdAppMutex()
	paths, err := defaultPaths()
	if err != nil {
		fatal(paths, err)
	}
	if err := os.MkdirAll(paths.Dir, 0o700); err != nil {
		fatal(paths, err)
	}
	front, err := fs.Sub(assets, "frontend")
	if err != nil {
		fatal(paths, err)
	}
	app := newApp(paths)
	err = wails.Run(&options.App{
		Title:            "LawBridge",
		Width:            1280,
		Height:           800,
		MinWidth:         720,
		MinHeight:        460,
		BackgroundColour: &options.RGBA{R: 13, G: 15, B: 20, A: 255},
		AssetServer:      &assetserver.Options{Assets: front},
		OnStartup:        app.startup,
		OnBeforeClose:    app.beforeClose,
		OnShutdown:       app.shutdown,
		Bind:             []any{app},
		Windows: &windows.Options{
			IsZoomControlEnabled: false,
			DisablePinchZoom:     true,
			WebviewUserDataPath:  filepath.Join(paths.Dir, "webview"),
			Theme:                windows.Dark,
		},
	})
	if err != nil {
		fatal(paths, err)
	}
}

// fatal records a startup error next to the app's data: a GUI-subsystem
// binary has no console to print to.
func fatal(p appPaths, err error) {
	logError(p, fmt.Errorf("LawBridge failed to start: %w", err))
	os.Exit(1)
}

// logError appends err to error.log in the data folder.
func logError(p appPaths, err error) {
	dir := p.Dir
	if dir == "" {
		dir = os.TempDir()
	}
	_ = os.MkdirAll(dir, 0o700)
	msg := fmt.Sprintf("%s %v\n", time.Now().Format(time.RFC3339), err)
	f, ferr := os.OpenFile(filepath.Join(dir, "error.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if ferr == nil {
		f.WriteString(msg)
		f.Close()
	}
	fmt.Fprint(os.Stderr, msg)
}
