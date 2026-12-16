package desktop

import "github.com/lawless0910/LawBridge/internal/sysinfo"

// NetCheckStart runs a network check from the tab's server. It is a run
// (run.go) on that one server: output and the end arrive as run events.
// sudo runs it as root (listening ports with their processes).
func (m *Manager) NetCheckStart(id string, c sysinfo.NetCheck, sudo bool) (RunStarted, error) {
	s, err := sysinfo.NetCheckScript(c)
	if err != nil {
		return RunStarted{}, err
	}
	return m.RunStart(RunRequest{Tabs: []string{id}, Script: s, Sudo: sudo})
}
