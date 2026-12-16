package firewall

import (
	"regexp"
	"slices"
	"strings"
)

// firewalld: the zones in use (the default one and every active one),
// read from the running firewall and from the permanent configuration;
// a rule only in one of them is marked. Changes go to both.

type fwdZone struct {
	name   string
	flags  string
	props  map[string]string
	riches []string
}

var fwdZoneHead = regexp.MustCompile(`^([A-Za-z0-9_.-]+)(?:\s+\(([^)]*)\))?\s*$`)

// parseZones reads "firewall-cmd --list-all-zones".
func parseZones(lines []string) map[string]*fwdZone {
	zones := map[string]*fwdZone{}
	var z *fwdZone
	inRich := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			z, inRich = nil, false
			continue
		}
		if !strings.HasPrefix(l, " ") && !strings.HasPrefix(l, "\t") {
			if m := fwdZoneHead.FindStringSubmatch(l); m != nil {
				z = &fwdZone{name: m[1], flags: m[2], props: map[string]string{}}
				zones[z.name] = z
				inRich = false
			}
			continue
		}
		if z == nil {
			continue
		}
		if strings.HasPrefix(l, "\t") || strings.HasPrefix(l, "        ") {
			if inRich {
				z.riches = append(z.riches, strings.TrimSpace(l))
			}
			continue
		}
		k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		inRich = k == "rich rules"
		if inRich && v != "" {
			z.riches = append(z.riches, v)
			continue
		}
		z.props[k] = v
	}
	return zones
}

// parseServices reads the <port .../> lines of the services' XML files:
// /etc overrides /usr/lib.
func parseServices(lines []string) map[string][]string {
	usr, etc := map[string][]string{}, map[string][]string{}
	proto := regexp.MustCompile(`protocol="([a-z]+)"`)
	port := regexp.MustCompile(`port="([0-9-]*)"`)
	for _, l := range lines {
		path, tag, ok := strings.Cut(l, ":<port")
		if !ok {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		name = strings.TrimSuffix(name, ".xml")
		pm, qm := port.FindStringSubmatch(tag), proto.FindStringSubmatch(tag)
		if pm == nil || qm == nil {
			continue
		}
		p := pm[1] + "/" + qm[1]
		if pm[1] == "" {
			p = qm[1]
		}
		if strings.HasPrefix(path, "/etc/") {
			etc[name] = append(etc[name], p)
		} else {
			usr[name] = append(usr[name], p)
		}
	}
	for k, v := range etc {
		usr[k] = v
	}
	return usr
}

func (s *State) parseFirewalld(sec map[string][]string) {
	s.Enabled = s.fwdRunning
	s.fwdEnabled = slices.ContainsFunc(sec["fwdenabled"], func(l string) bool { return strings.TrimSpace(l) == "enabled" })
	s.fwdDefault = first(sec["fwddefault"])
	s.fwdSvc = parseServices(sec["fwdsvc"])
	perm := parseZones(sec["fwdperm"])
	run := perm
	if s.fwdRunning {
		run = parseZones(sec["fwdzones"])
	} else {
		s.Notes = append(s.Notes, "firewalld đang tắt: hiện cấu hình permanent, sẽ có hiệu lực khi bật firewalld.")
	}
	active := map[string]bool{}
	for _, l := range sec["fwdactive"] {
		if !strings.HasPrefix(l, " ") && strings.TrimSpace(l) != "" {
			active[strings.Fields(l)[0]] = true
		}
	}
	var names []string
	for n, z := range run {
		if n == s.fwdDefault || active[n] || strings.Contains(z.flags, "active") {
			names = append(names, n)
		}
	}
	slices.SortFunc(names, func(a, b string) int {
		if a == s.fwdDefault {
			return -1
		}
		if b == s.fwdDefault {
			return 1
		}
		return strings.Compare(a, b)
	})
	for _, n := range names {
		z := run[n]
		zone := Zone{Name: n, Default: n == s.fwdDefault, Target: z.props["target"],
			Interfaces: strings.Fields(z.props["interfaces"]), Sources: strings.Fields(z.props["sources"])}
		if zone.Interfaces == nil {
			zone.Interfaces = []string{}
		}
		if zone.Sources == nil {
			zone.Sources = []string{}
		}
		s.Zones = append(s.Zones, zone)
		if zone.Default {
			s.Policy = fwdTargetPolicy(zone.Target)
		}
		pz := perm[n]
		where := func(kind, v string) string {
			inRun := slices.Contains(fwdItems(z, kind), v)
			inPerm := pz != nil && slices.Contains(fwdItems(pz, kind), v)
			switch {
			case !s.fwdRunning:
				return ""
			case inRun && !inPerm:
				return "runtime"
			case !inRun && inPerm:
				return "permanent"
			}
			return ""
		}
		add := func(kind, v string, r Rule) {
			r.Zone, r.Dir, r.Runtime = n, "in", where(kind, v)
			r.ID = "fwd|" + n + "|" + kind + "|" + v
			s.Rules = append(s.Rules, r)
		}
		seen := map[string]bool{}
		for _, kind := range []string{"service", "port", "rich"} {
			items := fwdItems(z, kind)
			if pz != nil && s.fwdRunning {
				for _, v := range fwdItems(pz, kind) {
					if !slices.Contains(items, v) {
						items = append(items, v)
					}
				}
			}
			for _, v := range items {
				if seen[kind+v] {
					continue
				}
				seen[kind+v] = true
				switch kind {
				case "service":
					r := Rule{Action: ActAllow, Service: v, Text: "service " + v}
					var protos, ports []string
					for _, p := range s.fwdSvc[v] {
						port, proto, ok := strings.Cut(p, "/")
						if !ok {
							continue
						}
						ports = append(ports, port)
						if !slices.Contains(protos, proto) {
							protos = append(protos, proto)
						}
					}
					r.Ports, r.Proto = strings.Join(ports, ","), strings.Join(protos, ",")
					if len(s.fwdSvc[v]) == 0 {
						r.Ports = "?" // unknown service: not taken for SSH
					}
					add(kind, v, r)
				case "port":
					port, proto, _ := strings.Cut(v, "/")
					add(kind, v, Rule{Action: ActAllow, Ports: port, Proto: proto, Text: "port " + v})
				case "rich":
					r := parseRich(v)
					add(kind, v, r)
				}
			}
		}
		for _, src := range zone.Sources {
			if zone.Target == "ACCEPT" {
				s.Rules = append(s.Rules, Rule{ID: "fwd|" + n + "|source|" + src, Dir: "in", Action: ActAllow, Source: src, Zone: n,
					Text: "source " + src + " (zone " + n + ", target ACCEPT)"})
			}
		}
	}
}

// fwdItems lists a zone's services, ports or rich rules.
func fwdItems(z *fwdZone, kind string) []string {
	switch kind {
	case "service":
		return strings.Fields(z.props["services"])
	case "port":
		return strings.Fields(z.props["ports"])
	case "rich":
		return z.riches
	}
	return nil
}

func fwdTargetPolicy(t string) string {
	switch t {
	case "ACCEPT":
		return ActAllow
	case "DROP":
		return ActDeny
	}
	return ActReject // default and %%REJECT%%
}

var (
	richFamily  = regexp.MustCompile(`family="(ipv[46])"`)
	richSource  = regexp.MustCompile(`source (?:NOT )?address="([^"]+)"`)
	richPort    = regexp.MustCompile(`port port="([0-9-]+)" protocol="([a-z]+)"`)
	richService = regexp.MustCompile(`service name="([^"]+)"`)
	richIface   = regexp.MustCompile(`interface name="([^"]+)"`)
	richAction  = regexp.MustCompile(`(?:^|\s)(accept|drop|reject)(?:\s|$)`)
)

// parseRich reads a rich rule.
func parseRich(v string) Rule {
	r := Rule{Action: ActOther, Text: v}
	if m := richFamily.FindStringSubmatch(v); m != nil {
		r.Family = m[1]
	}
	if m := richSource.FindStringSubmatch(v); m != nil {
		r.Source = m[1]
		if strings.Contains(v, "source NOT") {
			r.Source = "!" + m[1]
		}
	}
	if m := richPort.FindStringSubmatch(v); m != nil {
		r.Ports, r.Proto = m[1], m[2]
	}
	if m := richService.FindStringSubmatch(v); m != nil {
		r.Service = m[1]
	}
	if m := richIface.FindStringSubmatch(v); m != nil {
		r.Iface = m[1]
	}
	if m := richAction.FindStringSubmatch(v); m != nil {
		r.Action = map[string]string{"accept": ActAllow, "drop": ActDeny, "reject": ActReject}[m[1]]
	}
	return r
}
