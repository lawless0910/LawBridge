package guard

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEmbeddedFiles(t *testing.T) {
	files := map[string][]byte{
		"lawbridge-guard":         Script(),
		"lawbridge-sweep.service": SweepUnit(),
		"install.sh":              InstallScript(),
		"uninstall.sh":            UninstallScript(),
	}
	for name, b := range files {
		if len(b) == 0 {
			t.Errorf("%s is empty", name)
		}
		// A checkout with CRLF line ends would break bash on the server.
		if bytes.Contains(b, []byte("\r")) {
			t.Errorf("%s contains CR; check .gitattributes", name)
		}
	}
	if !bytes.HasPrefix(Script(), []byte("#!/bin/bash\n")) {
		t.Error("lawbridge-guard must start with #!/bin/bash")
	}
	if got := SHA256(); len(got) != 64 || strings.Trim(got, "0123456789abcdef") != "" {
		t.Errorf("SHA256() = %q", got)
	}
	// The sudoers rule and the unit must name the installed path.
	for name, b := range map[string][]byte{"install.sh": InstallScript(), "lawbridge-sweep.service": SweepUnit()} {
		if !bytes.Contains(b, []byte(Path)) {
			t.Errorf("%s does not mention %s", name, Path)
		}
	}
}

// bash finds a bash to run the guard's shell tests: Git Bash on Windows
// (System32\bash.exe would start WSL instead), bash from PATH elsewhere.
func bash(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		for _, p := range []string{
			filepath.Join(os.Getenv("ProgramFiles"), `Git\bin\bash.exe`),
			filepath.Join(os.Getenv("LOCALAPPDATA"), `Programs\Git\bin\bash.exe`),
		} {
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		t.Skip("Git Bash not found")
	}
	p, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not found")
	}
	return p
}

func TestHandshakeShellTests(t *testing.T) {
	cmd := exec.Command(bash(t), "tests/handshake_test.sh")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("guard/tests/handshake_test.sh failed: %v\n%s", err, out)
	}
	if !bytes.Contains(out, []byte("\n0 failed")) {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestModuleShellTests(t *testing.T) {
	cmd := exec.Command(bash(t), "tests/modules_test.sh")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("guard/tests/modules_test.sh failed: %v\n%s", err, out)
	}
	if !bytes.Contains(out, []byte("\n0 failed")) {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
