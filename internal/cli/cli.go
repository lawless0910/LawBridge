// Package cli is the lawbridge command (spec 7.2): it installs the guard on
// a server and gives the server internet access through this machine, from
// a terminal. It shares its data folder with the desktop app.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/lawless0910/LawBridge/internal/appdir"
	"github.com/lawless0910/LawBridge/internal/buildinfo"
	"github.com/lawless0910/LawBridge/internal/uplink"
)

// Exit codes.
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
)

// Env is what a command runs with.
type Env struct {
	Stdin  io.Reader // answers to questions
	Stdout io.Writer // results
	Stderr io.Writer // questions, progress and errors
	Paths  appdir.Paths
	// Interrupt delivers Ctrl+C (nil: never).
	Interrupt <-chan os.Signal
	// UseAgent tries keys from ssh-agent.
	UseAgent      bool
	ClientVersion string

	// For tests.
	LocalUser string                 // default user; "" = the current one
	Adjust    func(*uplink.Options)  // changes each session's options
	Now       func() time.Time       // for log --since
	Started   func(ctl *controlInfo) // called once a session is up

	con *console
}

// Main runs the command line of this process.
func Main() int {
	paths, err := appdir.Default()
	if err != nil {
		fmt.Fprintln(os.Stderr, "lawbridge:", err)
		return ExitError
	}
	sig := make(chan os.Signal, 4)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	return Run(os.Args[1:], &Env{
		Stdin:         os.Stdin,
		Stdout:        os.Stdout,
		Stderr:        os.Stderr,
		Paths:         paths,
		Interrupt:     sig,
		UseAgent:      true,
		ClientVersion: buildinfo.SSHVersion(buildinfo.Version),
	})
}

type command struct {
	name    string
	args    string
	summary string
	run     func(e *Env, args []string) int
}

func commands() []command {
	return []command{
		{"install", "<host> [--jump host]", "install the guard, its sudoers rule and boot sweep unit on a server", cmdInstall},
		{"uninstall", "<host> [--jump host]", "sweep and remove everything lawbridge installed on a server", cmdUninstall},
		{"connect", "<host> [flags]", "give the server internet access through this machine until Ctrl+C", cmdConnect},
		{"stop", "<host>", "end a running connect to a server", cmdStop},
		{"status", "<host> [--jump host]", "show the guard's view of a server (session, leftovers)", cmdStatus},
		{"sweep", "<host> [--jump host]", "clean up what earlier sessions left on a server", cmdSweep},
		{"log", "[--host h] [--since 1h]", "show the local audit log", cmdLog},
		{"profiles", "", "list the allowlist profiles in config.yaml", cmdProfiles},
		{"version", "", "print version information", cmdVersion},
	}
}

// Run executes the command line args (without the program name) and returns
// the process exit code.
func Run(args []string, e *Env) int {
	if e.con == nil {
		in := e.Stdin
		if in == nil {
			in = strings.NewReader("")
		}
		e.con = newConsole(in, e.Stderr)
	}
	if e.Now == nil {
		e.Now = time.Now
	}
	if len(args) == 0 {
		usage(e.Stderr)
		return ExitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(e.Stdout)
		return ExitOK
	case "--version":
		return cmdVersion(e, nil)
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(e, args[1:])
		}
	}
	fmt.Fprintf(e.Stderr, "lawbridge: unknown command %q\n\n", args[0])
	usage(e.Stderr)
	return ExitUsage
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: lawbridge <command> [arguments]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-10s %-26s %s\n", c.name, c.args, c.summary)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "<host> is user@host[:port] or a Host alias from ~/.ssh/config.")
	fmt.Fprintln(w, "Run lawbridge <command> -h for the flags of a command.")
}

func cmdVersion(e *Env, _ []string) int {
	fmt.Fprintf(e.Stdout, "lawbridge %s (%s, %s/%s)\n", buildinfo.Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	return ExitOK
}

// flags makes the flag set of a command; parse reads it.
func (e *Env) flags(name, args string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(e.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(e.Stderr, "Usage: lawbridge %s %s\n", name, args)
		fs.PrintDefaults()
	}
	return fs
}

// parse parses flags anywhere among the arguments (lawbridge connect node1
// --ttl 1h) and returns the others. done is set when the command should
// return code at once (-h, or a mistake already reported).
func parse(fs *flag.FlagSet, args []string, want int) (pos []string, code int, done bool) {
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return nil, ExitOK, true
			}
			return nil, ExitUsage, true
		}
		args = fs.Args()
		if len(args) == 0 {
			break
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	if len(pos) != want {
		fs.Usage()
		return nil, ExitUsage, true
	}
	return pos, 0, false
}

// interruptible returns a context that Ctrl+C cancels. release stops
// watching for Ctrl+C and cancels the context; call it before anything
// else waits for Ctrl+C.
func (e *Env) interruptible(parent context.Context) (ctx context.Context, release func()) {
	ctx, cancel := context.WithCancel(parent)
	quit, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-e.Interrupt:
			cancel()
		case <-quit:
		}
	}()
	return ctx, func() {
		close(quit)
		<-done
		cancel()
	}
}

func (e *Env) note(format string, a ...any) {
	fmt.Fprintf(e.Stderr, format+"\n", a...)
}

func (e *Env) fail(format string, a ...any) int {
	fmt.Fprintf(e.Stderr, "lawbridge: "+format+"\n", a...)
	return ExitError
}
