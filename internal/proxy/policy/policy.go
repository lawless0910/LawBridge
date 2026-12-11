// Package policy decides which proxy targets are allowed (spec section 7.4).
//
// Checks are applied in order:
//  1. the destination port must be allowed for the matching domain rule;
//  2. the hostname must match the allowlist (exact, or "*.suffix" wildcard);
//     IP literals are denied unless inside allow_cidrs;
//  3. every resolved IP must be outside the blocked ranges, unless inside
//     allow_cidrs.
//
// Dialing only the IPs that passed CheckIP (no re-resolve) is the caller's job.
package policy

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
)

// Default ports.
const (
	PortHTTPS = 443
	PortHTTP  = 80
)

// Rule allows a domain pattern on a set of ports.
type Rule struct {
	// Pattern is an exact hostname ("pypi.org") or a suffix wildcard
	// ("*.ubuntu.com", which matches "a.ubuntu.com" and "a.b.ubuntu.com"
	// but not "ubuntu.com" itself).
	Pattern string
	// Ports allowed for this pattern. Empty means 443 only.
	Ports []int
}

// blockedPrefixes are never dialed unless explicitly listed in allow_cidrs.
// The list is the spec's, plus IPv6 unspecified and multicast, which the
// security checklist (item 8) also requires blocking.
var blockedPrefixes = mustPrefixes(
	"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
	"169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
	"224.0.0.0/4", "240.0.0.0/4",
	"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "::ffff:0:0/96",
)

// Denial is returned when a target is refused by policy. Reason is a short
// machine-friendly code for the audit log.
type Denial struct {
	Reason string
	Detail string
}

func (d *Denial) Error() string { return "denied: " + d.Reason + ": " + d.Detail }

// IsDenial reports whether err is a policy denial.
func IsDenial(err error) bool {
	var d *Denial
	return errors.As(err, &d)
}

func deny(reason, format string, a ...any) error {
	return &Denial{Reason: reason, Detail: fmt.Sprintf(format, a...)}
}

type rule struct {
	exact  string // set for exact rules
	suffix string // ".ubuntu.com" for "*.ubuntu.com"
	ports  []int
}

// Policy is immutable after New and safe for concurrent use.
type Policy struct {
	rules      []rule
	allowCIDRs []netip.Prefix
}

// New validates rules and allowCIDRs and builds a Policy.
func New(rules []Rule, allowCIDRs []string) (*Policy, error) {
	p := &Policy{}
	for _, r := range rules {
		pat := normalizeHost(r.Pattern)
		var nr rule
		if rest, ok := strings.CutPrefix(pat, "*."); ok {
			if !validHostname(rest) || !strings.Contains(rest, ".") {
				return nil, fmt.Errorf("policy: invalid wildcard pattern %q (need at least *.example.com)", r.Pattern)
			}
			nr.suffix = "." + rest
		} else {
			if !validHostname(pat) {
				return nil, fmt.Errorf("policy: invalid domain pattern %q", r.Pattern)
			}
			nr.exact = pat
		}
		nr.ports = slices.Clone(r.Ports)
		if len(nr.ports) == 0 {
			nr.ports = []int{PortHTTPS}
		}
		for _, port := range nr.ports {
			if port < 1 || port > 65535 {
				return nil, fmt.Errorf("policy: invalid port %d for %q", port, r.Pattern)
			}
		}
		p.rules = append(p.rules, nr)
	}
	for _, c := range allowCIDRs {
		pfx, err := netip.ParsePrefix(strings.TrimSpace(c))
		if err != nil {
			return nil, fmt.Errorf("policy: invalid allow_cidrs entry %q: %w", c, err)
		}
		p.allowCIDRs = append(p.allowCIDRs, pfx.Masked())
	}
	return p, nil
}

// CheckTarget applies the port and hostname checks (steps 1 and 2).
// For an IP-literal host inside allow_cidrs it returns that IP in literal,
// so the caller skips DNS.
func (p *Policy) CheckTarget(host string, port int) (literal netip.Addr, err error) {
	if port < 1 || port > 65535 {
		return netip.Addr{}, deny("bad_port", "port %d", port)
	}
	h := normalizeHost(host)
	if ip, err := netip.ParseAddr(strings.Trim(h, "[]")); err == nil {
		ip = ip.Unmap()
		if !p.inAllowCIDRs(ip) {
			return netip.Addr{}, deny("ip_literal", "%s is an IP literal outside allow_cidrs", ip)
		}
		if port != PortHTTPS && port != PortHTTP {
			return netip.Addr{}, deny("port", "port %d not allowed for %s", port, ip)
		}
		return ip, nil
	}
	if !validHostname(h) {
		return netip.Addr{}, deny("bad_host", "invalid hostname %q", host)
	}
	matched := false
	for _, r := range p.rules {
		if !r.matches(h) {
			continue
		}
		matched = true
		if slices.Contains(r.ports, port) {
			return netip.Addr{}, nil
		}
	}
	if matched {
		return netip.Addr{}, deny("port", "port %d not allowed for %s", port, h)
	}
	return netip.Addr{}, deny("not_allowlisted", "%s is not in the allowlist", h)
}

// CheckIP applies step 3 to one resolved address.
func (p *Policy) CheckIP(ip netip.Addr) error {
	if !ip.IsValid() {
		return deny("bad_ip", "invalid address")
	}
	if p.inAllowCIDRs(ip.Unmap()) {
		return nil
	}
	for _, b := range blockedPrefixes {
		if b.Contains(ip) {
			return deny("blocked_ip", "%s is in blocked range %s", ip, b)
		}
	}
	// An IPv4-mapped address is caught by ::ffff:0:0/96 above, but check the
	// unmapped form too so the rule does not depend on how it was parsed.
	if ip.Is4In6() {
		return p.CheckIP(ip.Unmap())
	}
	return nil
}

func (p *Policy) inAllowCIDRs(ip netip.Addr) bool {
	for _, c := range p.allowCIDRs {
		if c.Contains(ip) {
			return true
		}
	}
	return false
}

func (r rule) matches(h string) bool {
	if r.exact != "" {
		return h == r.exact
	}
	return strings.HasSuffix(h, r.suffix) && len(h) > len(r.suffix)
}

func normalizeHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// validHostname accepts LDH labels separated by dots (plus "_", which some
// CDN hostnames use), up to 253 bytes.
func validHostname(h string) bool {
	if h == "" || len(h) > 253 {
		return false
	}
	for label := range strings.SplitSeq(h, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}

func mustPrefixes(ss ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(ss))
	for i, s := range ss {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}
