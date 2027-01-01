// Package netprobe collects local interface and routing evidence. It never
// contacts a router, changes an interface, or grants access to a service.
package netprobe

import (
	"cmp"
	"net/netip"
	"slices"
	"strings"
)

// A Link belongs to a single physical or logical network. The DHCP server is
// NOT necessarily a router. Keep the two fields separate even if IPs match.
type Link struct {
	Name               string
	Addresses          []netip.Addr
	Gateways           []netip.Addr
	Default4, Default6 bool
	DHCPv4             bool
	Server4, Server6   netip.Addr
}

// Inventory is local-only, including its addresses and device names. An
// unavailable routing API must not turn into a negative connectivity result.
type Inventory struct {
	Links       []Link
	RoutesKnown bool
}
type Source func() (Inventory, error)

type Family struct {
	Available    bool
	DefaultRoute bool
	Gateways     int
	DHCPServers  int
}

type Summary struct {
	Known, RoutesKnown bool
	IPv4, IPv6         Family
	DHCPGateways       int
}

type Snapshot struct {
	Summary
	links []Link
}

func Capture(source Source) Snapshot {
	if source == nil {
		source = system
	}
	raw, err := source()
	if err != nil {
		raw, err = interfaces()
		if err != nil {
			return Snapshot{}
		}
	}
	return summarize(raw)
}

func summarize(raw Inventory) Snapshot {
	s := Snapshot{Summary: Summary{Known: true, RoutesKnown: raw.RoutesKnown}}
	for _, link := range raw.Links {
		if strings.HasPrefix(strings.ToLower(link.Name), "losute-") {
			continue
		}
		link.Addresses = unique(link.Addresses, false)
		if len(link.Addresses) == 0 {
			continue
		}
		link.Gateways = unique(link.Gateways, true)
		s.addLink(link)
	}
	slices.SortStableFunc(s.links, func(a, b Link) int { return cmp.Compare(a.Name, b.Name) })
	return s
}

func (s *Snapshot) addLink(link Link) {
	v4 := slices.ContainsFunc(link.Addresses, netip.Addr.Is4)
	v6 := slices.ContainsFunc(link.Addresses, netip.Addr.Is6)
	if v4 {
		server := link.Server4.Unmap()
		hasDHCP := server.Is4() && valid(server, true)
		link.DHCPv4 = link.DHCPv4 || hasDHCP
		s.IPv4.addInterface(link.Default4, hasDHCP)
	}
	if v6 {
		server := link.Server6.Unmap()
		s.IPv6.addInterface(link.Default6, server.Is6() && valid(server, true))
	}
	for _, gw := range link.Gateways {
		if slices.Contains(link.Addresses, gw) {
			continue
		}
		switch {
		case gw.Is4() && v4:
			s.IPv4.Gateways++
			if link.DHCPv4 {
				s.DHCPGateways++
			}
		case gw.Is6() && v6:
			s.IPv6.Gateways++
		}
	}
	s.links = append(s.links, link)
}

func (f *Family) addInterface(defaultRoute, hasServer bool) {
	f.Available = true
	f.DefaultRoute = f.DefaultRoute || defaultRoute
	if hasServer {
		f.DHCPServers++
	}
}

func valid(ip netip.Addr, gateway bool) bool {
	return ip.IsGlobalUnicast() || gateway && ip.IsLinkLocalUnicast()
}

func unique(input []netip.Addr, gateway bool) []netip.Addr {
	out := make([]netip.Addr, 0, len(input))
	for _, ip := range input {
		ip = ip.Unmap().WithZone("")
		if valid(ip, gateway) {
			out = append(out, ip)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return slices.Compact(out)
}

// Equal includes private addresses so a handover between two networks with
// the same number of routes still invalidates observations on old sockets.
func (s Snapshot) Equal(other Snapshot) bool {
	return s.Summary == other.Summary && slices.EqualFunc(s.links, other.links, func(a, b Link) bool {
		return a.Name == b.Name && a.Default4 == b.Default4 && a.Default6 == b.Default6 &&
			a.DHCPv4 == b.DHCPv4 && a.Server4 == b.Server4 && a.Server6 == b.Server6 &&
			slices.Equal(a.Addresses, b.Addresses) && slices.Equal(a.Gateways, b.Gateways)
	})
}

// PublicRoute controls public STUN only. Link-local policy, private LAN ICE,
// configured private STUN and test transports are handled separately.
func (s Summary) PublicRoute(v6 bool) bool {
	f := s.IPv4
	if v6 {
		f = s.IPv6
	}
	return !s.Known || !s.RoutesKnown || f.DefaultRoute
}
