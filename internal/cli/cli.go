// Package cli parses the lawbridge command line and dispatches subcommands.
package cli

import (
	"fmt"
	"io"
	"runtime"
)

// Version is the release version, set at build time with
// -ldflags "-X github.com/lawless0910/LawBridge/internal/cli.Version=v0.1.0".
var Version = "dev"

// Exit codes.
const (
	ExitOK    = 0
	ExitError = 1
	ExitUsage = 2
)

type command struct {
	name    string
	args    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}

func commands() []command {
	return []command{
		{"install", "<host> [--jump host]", "install guard, sudoers rule and boot sweep unit on a server", notImplemented("install")},
		{"uninstall", "<host>", "sweep and remove everything lawbridge installed on a server", notImplemented("uninstall")},
		{"connect", "<host> [flags]", "open a session: give the server internet access through this machine", notImplemented("connect")},
		{"stop", "<host>", "end the running session to a server", notImplemented("stop")},
		{"status", "<host>", "show the guard's view of a server (session, leftovers)", notImplemented("status")},
		{"sweep", "<host>", "clean up leftovers of earlier sessions on a server", notImplemented("sweep")},
		{"log", "[--host h] [--since 1h]", "show the local audit log", notImplemented("log")},
		{"profiles", "", "list allowlist profiles", notImplemented("profiles")},
		{"version", "", "print version information", runVersion},
	}
}

// Run executes the command line args (without the program name) and returns
// the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return ExitUsage
	}
	switch args[0] {
	case "help", "-h", "--help":
		usage(stdout)
		return ExitOK
	case "--version":
		return runVersion(nil, stdout, stderr)
	}
	for _, c := range commands() {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "lawbridge: unknown command %q\n\n", args[0])
	usage(stderr)
	return ExitUsage
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Usage: lawbridge <command> [arguments]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Commands:")
	for _, c := range commands() {
		fmt.Fprintf(w, "  %-10s %-26s %s\n", c.name, c.args, c.summary)
	}
}

func runVersion(_ []string, stdout, _ io.Writer) int {
	fmt.Fprintf(stdout, "lawbridge %s (%s, %s/%s)\n", Version, runtime.Version(), runtime.GOOS, runtime.GOARCH)
	return ExitOK
}

func notImplemented(name string) func([]string, io.Writer, io.Writer) int {
	return func(_ []string, _, stderr io.Writer) int {
		fmt.Fprintf(stderr, "lawbridge: %s is not implemented yet\n", name)
		return ExitError
	}
}
