package sysinfo

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The services tool: systemd services, their state and their journal.
// The scripts run on the root shell; every name put into one is checked
// against unitRE first and single-quoted (unit names may hold \x2d
// escapes).

// ServicesScript lists the services: the ones systemd has loaded, then
// every unit file, for the services that are installed but not loaded.
const ServicesScript = `export LC_ALL=C SYSTEMD_COLORS=0
echo @@units; systemctl list-units --type=service --all --no-legend --plain --no-pager
echo @@files; systemctl list-unit-files --type=service --no-legend --no-pager
echo @@end
`

// Service is one systemd service.
type Service struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Load        string `json:"load"`    // loaded, not-found, masked…
	Active      string `json:"active"`  // active, inactive, failed…
	Sub         string `json:"sub"`     // running, exited, dead…
	Enabled     string `json:"enabled"` // enabled, disabled, static…; "" unknown
}

var unitRE = regexp.MustCompile(`^[A-Za-z0-9:_.\\-]+(@[A-Za-z0-9:_.\\-]*)?\.service$`)

func quote(s string) string { return "'" + s + "'" }

// CheckUnit says whether name is a service name a script can carry.
func CheckUnit(name string) error {
	if !unitRE.MatchString(name) || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "@.service") {
		return fmt.Errorf("tên service không hợp lệ: %q", name)
	}
	return nil
}

// ParseServices reads what ServicesScript printed, sorted by name.
func ParseServices(out string) ([]Service, error) {
	sec := sections(out)
	if _, ok := sec["end"]; !ok {
		return nil, fmt.Errorf("không đọc được danh sách service (%s)", lastLine(out))
	}
	files := map[string]string{}
	for _, l := range sec["files"] {
		if f := strings.Fields(l); len(f) >= 2 && strings.HasSuffix(f[0], ".service") {
			files[f[0]] = f[1]
		}
	}
	seen := map[string]bool{}
	var list []Service
	for _, l := range sec["units"] {
		f := strings.Fields(strings.TrimLeft(strings.TrimSpace(l), "●*× "))
		if len(f) < 4 || !strings.HasSuffix(f[0], ".service") || seen[f[0]] {
			continue
		}
		s := Service{Name: f[0], Load: f[1], Active: f[2], Sub: f[3], Description: strings.Join(f[4:], " ")}
		s.Enabled = files[s.Name]
		if s.Enabled == "" {
			if i := strings.IndexByte(s.Name, '@'); i > 0 { // an instance: its template's state
				s.Enabled = files[s.Name[:i]+"@.service"]
			}
		}
		if s.Load == "not-found" && s.Active == "inactive" {
			continue // a name something refers to, nothing installed
		}
		seen[s.Name] = true
		list = append(list, s)
	}
	for name, state := range files {
		if seen[name] || strings.HasSuffix(name, "@.service") {
			continue
		}
		s := Service{Name: name, Load: "loaded", Active: "inactive", Sub: "dead", Enabled: state}
		if state == "masked" {
			s.Load = "masked"
		}
		list = append(list, s)
	}
	slices.SortFunc(list, func(a, b Service) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// DetailScript shows one service: its properties and its unit file.
func DetailScript(unit string) (string, error) {
	if err := CheckUnit(unit); err != nil {
		return "", err
	}
	return `export LC_ALL=C SYSTEMD_COLORS=0
echo @@show; systemctl show ` + quote(unit) + ` -p Id,Description,LoadState,ActiveState,SubState,UnitFileState,FragmentPath,MainPID,ActiveEnterTimestamp,ExecMainStartTimestamp,MemoryCurrent,TasksCurrent,NRestarts,Result
echo @@end
systemctl cat --no-pager ` + quote(unit) + ` 2>&1
`, nil
}

// Detail is a service in full.
type Detail struct {
	Service
	Path     string `json:"path"`
	PID      int    `json:"pid"`
	Since    string `json:"since"`  // when it became active
	Memory   int64  `json:"memory"` // bytes; -1 unknown
	Tasks    int    `json:"tasks"`  // -1 unknown
	Restarts int    `json:"restarts"`
	Result   string `json:"result"` // success, exit-code, timeout…
	Unit     string `json:"unit"`   // systemctl cat
}

// ParseDetail reads what DetailScript printed.
func ParseDetail(out string) (Detail, error) {
	head, cat, ok := strings.Cut(strings.ReplaceAll(out, "\r", ""), "\n@@end\n")
	if !ok {
		head, cat, ok = strings.Cut(out, "@@end\n")
	}
	if !ok {
		return Detail{}, fmt.Errorf("không đọc được service (%s)", lastLine(out))
	}
	p := map[string]string{}
	for _, l := range sections(head)["show"] {
		if k, v, ok := strings.Cut(l, "="); ok {
			p[k] = v
		}
	}
	num := func(k string) int64 {
		n, err := strconv.ParseInt(p[k], 10, 64)
		if err != nil {
			return -1 // [not set], or a value systemd could not read
		}
		return n
	}
	d := Detail{
		Service: Service{Name: p["Id"], Description: p["Description"], Load: p["LoadState"],
			Active: p["ActiveState"], Sub: p["SubState"], Enabled: p["UnitFileState"]},
		Path: p["FragmentPath"], Since: p["ActiveEnterTimestamp"], Result: p["Result"],
		Memory: num("MemoryCurrent"), Tasks: int(num("TasksCurrent")),
		PID: max(0, int(num("MainPID"))), Restarts: max(0, int(num("NRestarts"))),
		Unit: strings.TrimRight(cat, "\n"),
	}
	if d.Since == "" {
		d.Since = p["ExecMainStartTimestamp"]
	}
	if d.Memory > 1<<60 { // UINT64_MAX: not counted
		d.Memory = -1
	}
	if d.Name == "" {
		return Detail{}, fmt.Errorf("không đọc được service (%s)", lastLine(head))
	}
	return d, nil
}

// LogQuery picks journal lines of a service.
type LogQuery struct {
	Unit     string `json:"unit"`
	Lines    int    `json:"lines"`    // the last n; 0 means 200
	Priority string `json:"priority"` // "", "warning", "err"
	Since    string `json:"since"`    // "", "1h", "24h", "today", "boot"
	Cursor   string `json:"cursor"`   // only lines after it (following)
}

var cursorRE = regexp.MustCompile(`^[A-Za-z0-9=;_\-]+$`)

var logSince = map[string]string{"1h": `--since "1 hour ago"`, "24h": `--since "24 hours ago"`, "today": "--since today", "boot": "-b"}

// LogScript reads the journal for q.
func LogScript(q LogQuery) (string, error) {
	if err := CheckUnit(q.Unit); err != nil {
		return "", err
	}
	cmd := []string{"journalctl", "--no-pager", "-o", "short-iso", "--show-cursor", "-u", quote(q.Unit)}
	switch q.Priority {
	case "":
	case "warning", "err":
		cmd = append(cmd, "-p", q.Priority)
	default:
		return "", fmt.Errorf("mức log không hợp lệ: %q", q.Priority)
	}
	if q.Cursor != "" {
		if !cursorRE.MatchString(q.Cursor) {
			return "", fmt.Errorf("cursor không hợp lệ")
		}
		cmd = append(cmd, "--after-cursor='"+q.Cursor+"'")
	} else {
		n := q.Lines
		if n <= 0 {
			n = 200
		}
		cmd = append(cmd, "-n", strconv.Itoa(min(n, 20000)))
		if q.Since != "" {
			s, ok := logSince[q.Since]
			if !ok {
				return "", fmt.Errorf("khoảng thời gian không hợp lệ: %q", q.Since)
			}
			cmd = append(cmd, s)
		}
	}
	return "export LC_ALL=C SYSTEMD_COLORS=0\n" + strings.Join(cmd, " "), nil
}

// Log is journal lines and where they stop.
type Log struct {
	Lines  []string `json:"lines"`
	Cursor string   `json:"cursor"` // "" when nothing was shown
}

// ParseLog reads what LogScript printed.
func ParseLog(out string) Log {
	var l Log
	for _, line := range strings.Split(strings.TrimRight(strings.ReplaceAll(out, "\r", ""), "\n"), "\n") {
		if c, ok := strings.CutPrefix(line, "-- cursor: "); ok {
			l.Cursor = strings.TrimSpace(c)
			continue
		}
		if line == "" || line == "-- No entries --" {
			continue
		}
		l.Lines = append(l.Lines, line)
	}
	return l
}

// Actions are what the services tool can do to a service.
var Actions = []string{"start", "stop", "restart", "reload", "enable", "disable"}

// ActionScript runs action on unit and shows the state after it.
func ActionScript(action, unit string) (string, error) {
	if err := CheckUnit(unit); err != nil {
		return "", err
	}
	if !slices.Contains(Actions, action) {
		return "", fmt.Errorf("thao tác không hợp lệ: %q", action)
	}
	return "export LC_ALL=C SYSTEMD_COLORS=0\nsystemctl " + action + " --no-ask-password " + quote(unit), nil
}
