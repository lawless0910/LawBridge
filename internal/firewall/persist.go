package firewall

import (
	"slices"
	"strings"
)

// How changes to a raw ruleset survive a reboot: the files the distro
// loads at boot and whether the service that loads them is on.

type persistInfo struct {
	files    []string
	nftDir   bool
	services []string
}

func parsePersist(lines []string) persistInfo {
	var p persistInfo
	for _, l := range lines {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "file":
			p.files = append(p.files, v)
		case "dir":
			p.nftDir = v == "/etc/nftables.d"
		case "service":
			p.services = append(p.services, v)
		}
	}
	return p
}

func (p persistInfo) has(f string) bool     { return slices.Contains(p.files, f) }
func (p persistInfo) service(s string) bool { return slices.Contains(p.services, s) }

// nftMain is the file nftables loads at boot, "" for none.
func (s *State) nftMain() string {
	for _, f := range []string{"/etc/nftables.nft", "/etc/sysconfig/nftables.conf", "/etc/nftables.conf"} {
		if s.persist.has(f) {
			return f
		}
	}
	return ""
}

// iptFiles are the files iptables rules are restored from at boot.
func (s *State) iptFiles() (v4, v6 string) {
	switch {
	case s.persist.has("/etc/iptables/rules.v4"):
		v4 = "/etc/iptables/rules.v4"
		if s.persist.has("/etc/iptables/rules.v6") {
			v6 = "/etc/iptables/rules.v6"
		}
	case s.persist.has("/etc/sysconfig/iptables"):
		v4 = "/etc/sysconfig/iptables"
		if s.persist.has("/etc/sysconfig/ip6tables") {
			v6 = "/etc/sysconfig/ip6tables"
		}
	case s.init == "openrc" || strings.Contains(s.OS, "alpine"):
		// Alpine's iptables service saves and loads these (they may not
		// exist yet).
		v4, v6 = "/etc/iptables/rules-save", "/etc/iptables/rules6-save"
	}
	return v4, v6
}

// persistWord says, for people, how changes are kept.
func (s *State) persistWord() string {
	switch s.Backend {
	case BackendUFW:
		return "ufw lưu quy tắc của nó và nạp lại khi khởi động."
	case BackendFirewalld:
		return "Thay đổi được ghi cả vào cấu hình permanent của firewalld."
	case BackendNft, BackendNone:
		if !s.HasTool("nft") {
			break
		}
		main := s.nftMain()
		if main == "" {
			return ""
		}
		svc := s.persist.service("nftables")
		if !svc {
			return "Quy tắc được ghi vào " + main + ", nhưng dịch vụ nftables chưa bật nên chưa tự nạp khi khởi động."
		}
		return "Quy tắc được ghi vào " + main + " (dịch vụ nftables nạp lại khi khởi động)."
	case BackendIptables:
		v4, _ := s.iptFiles()
		if v4 == "" {
			return ""
		}
		return "Quy tắc được ghi vào " + v4 + "."
	}
	return ""
}
