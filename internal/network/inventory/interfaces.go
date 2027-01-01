package inventory

import (
	"net"
	"net/netip"
	"slices"
)

// Portable fallback when a platform denies access to its route table.
func interfaces() (Inventory, error) {
	nics, err := net.Interfaces()
	if err != nil {
		return Inventory{}, err
	}
	var inv Inventory
	for _, nic := range nics {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := nic.Addrs()
		if err != nil {
			continue
		}
		link := Link{Name: nic.Name}
		for _, a := range addresses {
			if prefix, err := netip.ParsePrefix(a.String()); err == nil {
				link.Addresses = append(link.Addresses, prefix.Addr())
			}
		}
		inv.Links = append(inv.Links, link)
	}
	return inv, nil
}

// Source selection on a connected UDP socket does not send a datagram.
// This also detects Android's translated IPv4 stack on IPv6-only carriers.
func routeSource(v6 bool) netip.Addr {
	network, host := "udp4", "192.0.2.1:9"
	if v6 {
		network, host = "udp6", "[2001:db8::1]:9"
	}
	c, err := net.DialUDP(network, nil, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(host)))
	if err != nil {
		return netip.Addr{}
	}
	defer func() { _ = c.Close() }()
	return c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
}

func (inv *Inventory) supplementRoutes(source func(bool) netip.Addr) {
	for _, v6 := range []bool{false, true} {
		if inv.hasDefaultSource(v6) {
			continue
		}
		ip := source(v6).Unmap()
		if ip.IsGlobalUnicast() && ip.Is6() == v6 {
			inv.markDefault(ip)
		}
	}
}

func (inv *Inventory) hasDefaultSource(v6 bool) bool {
	for _, link := range inv.Links {
		if v6 && !link.Default6 || !v6 && !link.Default4 {
			continue
		}
		for _, ip := range link.Addresses {
			if ip.IsGlobalUnicast() && ip.Unmap().Is6() == v6 {
				return true
			}
		}
	}
	return false
}

func (inv *Inventory) markDefault(ip netip.Addr) {
	assigned := false
	for i := range inv.Links {
		link := &inv.Links[i]
		if !slices.ContainsFunc(link.Addresses, func(addr netip.Addr) bool { return addr.Unmap() == ip }) {
			continue
		}
		link.Default4 = link.Default4 || ip.Is4()
		link.Default6 = link.Default6 || ip.Is6()
		assigned = true
	}
	if !assigned {
		inv.Links = append(inv.Links, Link{Name: "route", Addresses: []netip.Addr{ip}, Default4: ip.Is4(), Default6: ip.Is6()})
	}
}
