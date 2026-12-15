package config

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
)

// privateNets are the private and CGNAT address ranges that may be reached
// from sandboxes when explicitly listed in egress.allow_private. Loopback,
// link-local (including cloud metadata), unspecified, multicast, and reserved
// ranges are intentionally excluded and can never be allowlisted.
var privateNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"10.0.0.0/8",
		"100.64.0.0/10",
		"172.16.0.0/12",
		"192.168.0.0/16",
		"fc00::/7",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// PrivateAddr reports whether ip falls in an RFC 1918, CGNAT (100.64.0.0/10),
// or IPv6 ULA (fc00::/7) range that egress.allow_private may permit.
func PrivateAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	for _, n := range privateNets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

func isPrivatePrefix(p netip.Prefix) bool {
	for _, priv := range privateNets {
		if priv.Contains(p.Addr()) && p.Bits() >= priv.Bits() {
			return true
		}
	}
	return false
}

// PrivateAllowlist matches private destinations explicitly permitted by
// egress.allow_private: exact hostnames, "*.domain" wildcards, IP addresses,
// and CIDRs within private ranges.
type PrivateAllowlist struct {
	prefixes  []netip.Prefix
	hosts     []string
	wildcards []string // each starts with ".", e.g. ".internal.example.com"
}

// ParsePrivateAllowlist validates and compiles egress.allow_private entries.
func ParsePrivateAllowlist(entries []string) (*PrivateAllowlist, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := &PrivateAllowlist{}
	var errs []error
	for i, raw := range entries {
		if err := out.add(raw); err != nil {
			errs = append(errs, fmt.Errorf("egress.allow_private[%d]: %w", i, err))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

func (a *PrivateAllowlist) add(raw string) error {
	if raw == "" || strings.ContainsAny(raw, " \t\r\n") {
		return fmt.Errorf("invalid entry %q: must be a non-empty hostname, wildcard, IP, or CIDR without whitespace", raw)
	}
	if strings.Contains(raw, "/") {
		p, err := netip.ParsePrefix(raw)
		if err != nil {
			return fmt.Errorf("invalid CIDR %q: %w", raw, err)
		}
		if p.Addr().Is4In6() {
			return fmt.Errorf("invalid CIDR %q: use IPv4 notation instead of IPv4-mapped IPv6", raw)
		}
		if p.Masked() != p {
			return fmt.Errorf("invalid CIDR %q: host bits must be zero (try %s)", raw, p.Masked())
		}
		if !isPrivatePrefix(p) {
			return fmt.Errorf("CIDR %q must be inside a private range (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, or fc00::/7)", raw)
		}
		a.prefixes = append(a.prefixes, p)
		return nil
	}
	if ip, err := netip.ParseAddr(raw); err == nil {
		if ip.Zone() != "" {
			return fmt.Errorf("invalid IP %q: zone identifiers are not supported", raw)
		}
		ip = ip.Unmap()
		if !PrivateAddr(ip) {
			return fmt.Errorf("IP %q must be a private address (10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 100.64.0.0/10, or fc00::/7)", raw)
		}
		a.prefixes = append(a.prefixes, netip.PrefixFrom(ip, ip.BitLen()))
		return nil
	}
	h := strings.ToLower(strings.TrimSuffix(raw, "."))
	wildcard := false
	if rest, ok := strings.CutPrefix(h, "*."); ok {
		wildcard = true
		h = rest
	}
	if h == "" || len(h) > 253 {
		return fmt.Errorf("invalid host pattern %q", raw)
	}
	labels := strings.Split(h, ".")
	for _, l := range labels {
		if !validLabel(l) {
			return fmt.Errorf("invalid host pattern %q: %q is not a valid hostname label", raw, l)
		}
	}
	if isAllDigits(labels[len(labels)-1]) {
		return fmt.Errorf("invalid host or IP %q", raw)
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return fmt.Errorf("host pattern %q: localhost cannot be allowed", raw)
	}
	if wildcard {
		a.wildcards = append(a.wildcards, "."+h)
	} else {
		a.hosts = append(a.hosts, h)
	}
	return nil
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Allows reports whether a private destination (host, ip) matches the
// allowlist. Callers must still enforce that ip is a private address and not
// loopback, link-local, inside the guest pool, or a local host interface IP.
func (a *PrivateAllowlist) Allows(host string, ip netip.Addr) bool {
	if a == nil {
		return false
	}
	ip = ip.Unmap()
	if ip.IsValid() {
		for _, p := range a.prefixes {
			if p.Contains(ip) {
				return true
			}
		}
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host != "" {
		for _, h := range a.hosts {
			if h == host {
				return true
			}
		}
		for _, suffix := range a.wildcards {
			if strings.HasSuffix(host, suffix) && len(host) > len(suffix) {
				return true
			}
		}
	}
	return false
}
