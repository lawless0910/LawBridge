package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/lawless0910/LawBridge/internal/buildinfo"
)

func run(args ...string) (code int, stdout, stderr string) {
	var o, e bytes.Buffer
	code = Run(args, &o, &e)
	return code, o.String(), e.String()
}

func TestVersion(t *testing.T) {
	for _, arg := range []string{"version", "--version"} {
		code, out, _ := run(arg)
		if code != ExitOK {
			t.Fatalf("%s: exit %d", arg, code)
		}
		if !strings.HasPrefix(out, "lawbridge "+buildinfo.Version+" ") {
			t.Fatalf("%s: unexpected output %q", arg, out)
		}
	}
}

func TestNoArgsPrintsUsage(t *testing.T) {
	code, _, errOut := run()
	if code != ExitUsage || !strings.Contains(errOut, "Usage: lawbridge") {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}

func TestHelp(t *testing.T) {
	code, out, _ := run("help")
	if code != ExitOK || !strings.Contains(out, "connect") {
		t.Fatalf("exit %d, stdout %q", code, out)
	}
}

func TestUnknownCommand(t *testing.T) {
	code, _, errOut := run("frobnicate")
	if code != ExitUsage || !strings.Contains(errOut, `unknown command "frobnicate"`) {
		t.Fatalf("exit %d, stderr %q", code, errOut)
	}
}
