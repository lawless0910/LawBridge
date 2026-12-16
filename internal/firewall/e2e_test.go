package firewall

import (
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestE2E changes the firewall of the machine it runs on, as root, and
// checks that each change is made, kept or rolled back. Only for
// throwaway containers: it runs when FW_E2E=1, e.g.
//
//	GOOS=linux CGO_ENABLED=0 go test -c -o fw.test ./internal/firewall
//	docker run --rm --privileged -v $PWD:/t ubuntu:24.04 sh -c '... FW_E2E=1 /t/fw.test -test.run E2E -test.v'
func TestE2E(t *testing.T) {
	if os.Getenv("FW_E2E") != "1" {
		t.Skip("FW_E2E=1 runs it, in a throwaway container only")
	}
	gather := func() State {
		t.Helper()
		out, _ := exec.Command("sh", "-c", GatherScript).CombinedOutput()
		s, err := Parse(string(out), sshConn)
		if err != nil {
			t.Fatalf("parse: %v\n%s", err, out)
		}
		return s
	}
	run := func(script string) string {
		t.Helper()
		out, err := exec.Command("sh", "-c", script).CombinedOutput()
		if err != nil {
			t.Logf("script failed: %v\n%s", err, out)
		}
		return string(out)
	}
	// What a firewall does, without rule IDs (nft handles change on
	// restore) and counters.
	shape := func(s State) string {
		var lines []string
		for _, r := range s.Rules {
			lines = append(lines, fmt.Sprintf("%s %s %s %s %s %s %s %s %v\n", r.Dir, r.Action, r.Proto, r.Ports, r.Source, r.Iface, r.Zone, r.Comment, r.Runtime))
		}
		if s.Backend == BackendFirewalld {
			slices.Sort(lines) // listed in no fixed order
		}
		return fmt.Sprintf("%s enabled=%v policy=%s\n", s.Backend, s.Enabled, s.Policy) + strings.Join(lines, "")
	}
	apply := func(t *testing.T, s State, c Change, seconds int) (Plan, string) {
		t.Helper()
		if c.Op == OpDelete && strings.HasPrefix(c.Rule, "~") {
			// "~text": the first rule that can be deleted and says text
			// (IDs may change on a restore: nft handles do).
			for _, r := range s.Rules {
				if r.ID != "" && strings.Contains(r.Text, c.Rule[1:]) {
					c.Rule = r.ID
					break
				}
			}
		}
		p, err := s.Plan(c)
		if err != nil {
			t.Fatalf("plan %+v: %v", c, err)
		}
		t.Logf("%s\n  %s", p.Summary, strings.Join(p.Commands, "\n  "))
		out := run(s.ArmScript(seconds))
		dir := ""
		for _, l := range strings.Split(out, "\n") {
			if v, ok := strings.CutPrefix(l, "@@armed "); ok {
				dir = strings.TrimSpace(v)
			}
		}
		if !RollbackDirRE.MatchString(dir) {
			t.Fatalf("arm: %s", out)
		}
		if out := run(p.Script()); !strings.Contains(out, "@@done") {
			t.Fatalf("apply: %s", out)
		}
		return p, dir
	}

	changes := strings.Split(os.Getenv("FW_CHANGES"), ";")
	for _, spec := range changes {
		if spec == "" {
			continue
		}
		var c Change
		for _, kv := range strings.Split(spec, ",") {
			k, v, _ := strings.Cut(kv, "=")
			switch k {
			case "op":
				c.Op = v
			case "ports":
				c.Ports = v
			case "proto":
				c.Proto = v
			case "source":
				c.Source = v
			case "comment":
				c.Comment = v
			case "policy":
				c.Policy = v
			case "rule":
				c.Rule = v
			case "zone":
				c.Zone = v
			}
		}
		t.Run(spec, func(t *testing.T) {
			before := gather()
			// 1. Not kept: the watchdog restores it by itself.
			_, dir := apply(t, before, c, 4)
			changed := gather()
			if shape(changed) == shape(before) {
				// Already so: let the rollback go before the next change.
				for RollbackDirRE.MatchString(dir) && gather().Pending != "" {
					time.Sleep(time.Second)
				}
				t.Skipf("nothing to change:\n%s", shape(changed))
			}
			if changed.Pending == "" {
				t.Fatal("no pending rollback seen")
			}
			time.Sleep(9 * time.Second)
			after := gather()
			if shape(after) != shape(before) {
				t.Fatalf("not rolled back:\nbefore\n%s\nafter\n%s\nlog: %s", shape(before), shape(after), run("cat /run/fw-rollback.log"))
			}
			if after.RolledBack == "" || after.Pending != "" {
				t.Fatalf("rolled back %q pending %q", after.RolledBack, after.Pending)
			}

			// 2. Undone at once.
			_, dir = apply(t, after, c, 60)
			rs, _ := RevertScript(dir)
			if out := run(rs); !strings.Contains(out, "@@reverted") {
				t.Fatalf("revert: %s", out)
			}
			if now := gather(); shape(now) != shape(before) || now.Pending != "" {
				t.Fatalf("not reverted:\n%s", shape(now))
			}

			// 3. Kept: it stays, and is saved for boot.
			p, dir := apply(t, gather(), c, 4)
			ks, _ := KeepScript(dir, p)
			out := run(ks)
			if !strings.Contains(out, "@@kept") || !strings.Contains(out, "@@done") {
				t.Fatalf("keep: %s", out)
			}
			time.Sleep(6 * time.Second)
			kept := gather()
			if shape(kept) != shape(changed) || kept.Pending != "" || kept.RolledBack != "" {
				t.Fatalf("not kept:\n%s\nwant\n%s", shape(kept), shape(changed))
			}
			t.Logf("kept; persist: %s", p.Persist)
		})
	}
	if t.Failed() {
		return
	}
	if out := run("ls /run | grep fw-rollback"); strings.Contains(out, "fw-rollback.") && !strings.Contains(out, "fw-rollback.l") {
		t.Fatalf("left over: %s", out)
	}
}
