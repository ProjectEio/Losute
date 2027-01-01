package direct

import (
	"net/netip"

	"github.com/pion/ice/v4"
)

func (s *Session) canOpenTCP(n ice.NetworkType) bool {
	return !s.opts.LoopbackOnly && s.opts.iceNet == nil &&
		(n == ice.NetworkTypeTCP6 || n == ice.NetworkTypeTCP4 && s.plan.Load().IPv4.TCPCount() > 0)
}

var nonPublicTCP = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}

// SO is for public endpoints only. Private addresses and loopback are
// handled exclusively by normal ICE, with its existing interface policy.
func publicTCP(ep netip.AddrPort) bool {
	ip := ep.Addr()
	if ep.Port() < 1024 || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if !ip.Is4() && ip.As16()[0]&0xe0 != 0x20 {
		return false
	}
	for _, blocked := range nonPublicTCP {
		if blocked.Contains(ip) {
			return false
		}
	}
	return true
}

// ICE offers are ordered immutable prefixes. Both sides can therefore agree
// on one global TCP6 pair without publishing a second address or guessing ports.
func tcp6Endpoint(o offer) netip.AddrPort {
	for _, raw := range o.Candidates {
		c, err := ice.UnmarshalCandidate(raw)
		if err != nil || c.NetworkType() != ice.NetworkTypeTCP6 || c.Component() != 1 ||
			c.Type() != ice.CandidateTypeHost || c.TCPType() != ice.TCPTypePassive || c.Port() > 65535 {
			continue
		}
		ip, err := netip.ParseAddr(c.Address())
		ep := netip.AddrPortFrom(ip, uint16(c.Port()))
		if err == nil && ip.Is6() && publicTCP(ep) {
			return ep
		}
	}
	return netip.AddrPort{}
}
