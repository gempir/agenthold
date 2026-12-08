package egress

import (
	"net/netip"

	"github.com/gempir/agenthold/internal/config"
)

// PrivateAllowlist permits specific private-network destinations through the
// egress proxy.
type PrivateAllowlist = config.PrivateAllowlist

// ParsePrivateAllowlist validates and compiles egress.allow_private entries.
func ParsePrivateAllowlist(entries []string) (*PrivateAllowlist, error) {
	return config.ParsePrivateAllowlist(entries)
}

// PrivateAddr reports whether ip falls in a private/CGNAT/ULA range that
// egress.allow_private may permit.
func PrivateAddr(ip netip.Addr) bool {
	return config.PrivateAddr(ip)
}

// blockedNets are blocked by default from sandboxes: private networks,
// loopback, link-local (including cloud metadata at 169.254.169.254), CGNAT,
// multicast and reserved ranges. Only ranges in PrivateAddr may be opened
// via egress.allow_private.
var blockedNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8", "169.254.0.0/16", "172.16.0.0/12",
		"192.0.0.0/24", "192.168.0.0/16", "198.18.0.0/15", "224.0.0.0/4", "240.0.0.0/4",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8", "64:ff9b::/96",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// PublicAddr reports whether ip is a destination sandboxes may reach.
func PublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return false
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}
