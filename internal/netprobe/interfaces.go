package netprobe

import (
	"net"
	"net/netip"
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
		present := false
		for _, l := range inv.Links {
			if v6 && l.Default6 || !v6 && l.Default4 {
				for _, addr := range l.Addresses {
					if addr.IsGlobalUnicast() && addr.Unmap().Is6() == v6 {
						present = true
						break
					}
				}
			}
		}
		if present {
			continue
		}
		ip := source(v6)
		if !ip.IsGlobalUnicast() || ip.Is6() != v6 {
			continue
		}
		assigned := false
		for i, l := range inv.Links {
			for _, address := range l.Addresses {
				if address.Unmap() != ip {
					continue
				}
				if v6 {
					inv.Links[i].Default6 = true
				} else {
					inv.Links[i].Default4 = true
				}
				assigned = true
			}
		}
		if !assigned {
			inv.Links = append(inv.Links, Link{Name: "route", Addresses: []netip.Addr{ip}, Default4: !v6, Default6: v6})
		}
	}
}
