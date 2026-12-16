// Package uplinktest plays a Linux server for uplink tests: it answers the
// commands LawBridge sends (guard check, install and uninstall through
// sudo, and proxy-guard start) on an sshtest server. Nothing runs for
// real.
package uplinktest

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lawless0910/LawBridge/guard"
	"github.com/lawless0910/LawBridge/internal/sshtest"
)

// SudoPrompt must match uplink.SudoPrompt (not imported, to keep this
// package free of the code it tests).
const SudoPrompt = "PROXY_SUDO_PASSWORD:"

const stage = "/tmp/proxy.Stage123"

// Host is a fake server. Set the fields before use; read the counters
// with the methods.
type Host struct {
	Installed    bool   // the guard is installed and allowed for the user
	SudoPassword string // "" = sudo needs no password
	OSRelease    string // default: Ubuntu 24.04
	// Probe runs in the guard before READY, with the forwarded port and
	// the token, like a tool on the server using the proxy.
	Probe func(port int, token string) error
	// Leftovers are what "status" reports an earlier session left behind;
	// "sweep" clears them.
	Leftovers []string
	// Modules the server has (default shell and apt); the guard applies
	// those it is asked for and reports the others as not-found.
	Modules []string

	mu       sync.Mutex
	files    map[string][]byte
	sessions int
	stops    int
	eofs     int
	hbs      int
	running  bool
}

// Exec is the sshtest exec handler.
func (h *Host) Exec(e *sshtest.Exec) uint32 {
	e.Command = unwrapElevate(e.Command)
	cmd := e.Command
	switch {
	case cmd == "sh -s":
		io.ReadAll(e.Stdin)
		h.mu.Lock()
		installed := h.Installed
		h.mu.Unlock()
		osr := h.OSRelease
		if osr == "" {
			osr = "ID=ubuntu\nID_LIKE=debian\nVERSION_ID=\"24.04\"\n"
		}
		if installed {
			fmt.Fprintf(e.Stdout, "STAT root:root:755:regular file\nSHA %s\nSUDO yes\n", guard.SHA256())
		} else {
			fmt.Fprint(e.Stdout, "STAT \nSHA \nSUDO no\n")
		}
		fmt.Fprint(e.Stdout, "DIR /usr/local/sbin root:root:755\nDIR /usr/local root:root:755\nDIR /usr root:root:755\nOS-RELEASE\n"+osr)
		return 0
	case cmd == "mktemp -d /tmp/proxy.XXXXXXXX":
		fmt.Fprintln(e.Stdout, stage)
		return 0
	case strings.HasPrefix(cmd, "cat > "+stage+"/"):
		b, _ := io.ReadAll(e.Stdin)
		h.mu.Lock()
		if h.files == nil {
			h.files = map[string][]byte{}
		}
		h.files[strings.TrimPrefix(cmd, "cat > "+stage+"/")] = b
		h.mu.Unlock()
		return 0
	case cmd == "rm -rf "+stage:
		return 0
	case strings.HasPrefix(cmd, "sudo -p "+SudoPrompt+" "):
		return h.sudo(e, strings.TrimPrefix(cmd, "sudo -p "+SudoPrompt+" "))
	case cmd == "sudo -n "+guard.Path+" start":
		return h.guard(e)
	case cmd == "sudo -n "+guard.Path+" status":
		return h.status(e)
	case cmd == "sudo -n "+guard.Path+" sweep":
		return h.sweep(e)
	}
	fmt.Fprintf(e.Stderr, "uplinktest: unexpected command %q\n", cmd)
	return 127
}

func (h *Host) sudo(e *sshtest.Exec, cmd string) uint32 {
	if !e.PTY {
		io.WriteString(e.Stdout, "sudo: a terminal is required\r\n")
		return 1
	}
	if h.SudoPassword != "" {
		br := bufio.NewReader(e.Stdin)
		ok := false
		for range 3 {
			io.WriteString(e.Stdout, SudoPrompt)
			line, err := br.ReadString('\n')
			if err != nil {
				return 1
			}
			if strings.TrimSuffix(line, "\n") == h.SudoPassword {
				ok = true
				break
			}
			io.WriteString(e.Stdout, "\r\nSorry, try again.\r\n")
		}
		if !ok {
			io.WriteString(e.Stdout, "sudo: 3 incorrect password attempts\r\n")
			return 1
		}
	}
	switch {
	case strings.HasPrefix(cmd, "sh "+stage+"/install.sh "+stage+" "):
		h.mu.Lock()
		sum := sha256.Sum256(h.files["proxy-guard"])
		good := hex.EncodeToString(sum[:]) == guard.SHA256()
		if good {
			h.Installed = true
		}
		h.mu.Unlock()
		if !good {
			io.WriteString(e.Stdout, "PROXY-INSTALL-ERR guard checksum mismatch after copying\r\n")
			return 1
		}
		io.WriteString(e.Stdout, "PROXY-INSTALL-OK\r\n")
	case cmd == "sh "+stage+"/uninstall.sh":
		h.mu.Lock()
		h.Installed = false
		h.mu.Unlock()
		io.WriteString(e.Stdout, "PROXY-UNINSTALL-OK\r\n")
	default:
		fmt.Fprintf(e.Stdout, "uplinktest: unexpected sudo command %q\r\n", cmd)
		return 1
	}
	return 0
}

// guard plays proxy-guard start: handshake, READY, heartbeats, stop.
func (h *Host) guard(e *sshtest.Exec) uint32 {
	h.mu.Lock()
	installed := h.Installed
	h.mu.Unlock()
	if !installed {
		io.WriteString(e.Stderr, "sudo: a password is required\n")
		return 1
	}
	br := bufio.NewReader(e.Stdin)
	hs := map[string]string{}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			return 1
		}
		line = strings.TrimSuffix(line, "\n")
		if line == "go" {
			break
		}
		k, v, _ := strings.Cut(line, "=")
		hs[k] = v
	}
	h.mu.Lock()
	if h.running {
		h.mu.Unlock()
		io.WriteString(e.Stdout, "ERR busy session=0000000000000000 user=other since=1\n")
		return 1
	}
	h.running = true
	h.sessions++
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.running = false
		h.mu.Unlock()
	}()
	io.WriteString(e.Stdout, "WARN apt apt without sudo (apt list, apt-cache) cannot read /etc/apt/apt.conf.d/99proxy while the session is open\n")
	if h.Probe != nil {
		port, _ := strconv.Atoi(hs["port"])
		if err := h.Probe(port, hs["token"]); err != nil {
			fmt.Fprintf(e.Stdout, "ERR probe %v\n", err)
			return 1
		}
	}
	ttl, _ := strconv.Atoi(hs["ttl"])
	has := h.Modules
	if has == nil {
		has = []string{"shell", "apt"}
	}
	applied, skipped := "firewall", ""
	for _, m := range strings.Split(hs["apply"], ",") {
		switch {
		case m == "":
		case slices.Contains(has, m):
			applied += "," + m
		default:
			if skipped != "" {
				skipped += ","
			}
			skipped += m + ":not-found"
		}
	}
	fmt.Fprintf(e.Stdout, "READY distro=ubuntu version=24.04 mode=systemd applied=%s skipped=%s expires=%d\n",
		applied, skipped, time.Now().Unix()+int64(ttl))
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			h.mu.Lock()
			h.eofs++
			h.mu.Unlock()
			return 0
		}
		switch strings.TrimSpace(line) {
		case "hb":
			h.mu.Lock()
			h.hbs++
			h.mu.Unlock()
		case "stop":
			h.mu.Lock()
			h.stops++
			h.mu.Unlock()
			io.WriteString(e.Stdout, "INFO ending: stop\nREVERTED ok\n")
			return 0
		}
	}
}

// Counts reports how many sessions started, ended with "stop", and ended
// with the channel closing (EOF).
func (h *Host) Counts() (sessions, stops, eofs int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions, h.stops, h.eofs
}

// IsInstalled reports whether the fake guard is installed.
func (h *Host) IsInstalled() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.Installed
}

// status plays proxy-guard status.
func (h *Host) status(e *sshtest.Exec) uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.Installed {
		io.WriteString(e.Stderr, "sudo: a password is required\n")
		return 1
	}
	if h.running {
		io.WriteString(e.Stdout, "SESSION id=0123456789abcdef user=tester since=1 expires=2 client=127.0.0.1\n")
	} else {
		io.WriteString(e.Stdout, "SESSION none\n")
	}
	for _, l := range h.Leftovers {
		io.WriteString(e.Stdout, "LEFTOVER "+l+"\n")
	}
	if len(h.Leftovers) == 0 {
		io.WriteString(e.Stdout, "CLEAN yes\n")
	} else {
		io.WriteString(e.Stdout, "CLEAN no\n")
	}
	return 0
}

// sweep plays proxy-guard sweep.
func (h *Host) sweep(e *sshtest.Exec) uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if !h.Installed {
		io.WriteString(e.Stderr, "sudo: a password is required\n")
		return 1
	}
	if h.running {
		io.WriteString(e.Stdout, "ERR busy session=0123456789abcdef user=tester since=1\n")
		return 1
	}
	h.Leftovers = nil
	io.WriteString(e.Stdout, "SWEPT ok\n")
	return 0
}

// unwrapElevate turns the app's sudo-or-doas wrapper back into its sudo
// command, which is what this fake understands.
func unwrapElevate(cmd string) string {
	const pre = "sh -c 'if command -v sudo >/dev/null 2>&1; then exec "
	rest, ok := strings.CutPrefix(cmd, pre)
	if !ok {
		return cmd
	}
	s, _, _ := strings.Cut(rest, "; else exec doas ")
	return s
}
