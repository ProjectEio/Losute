package inventory

import (
	"net/netip"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

func socketIP(a windows.SocketAddress) netip.Addr {
	if a.Sockaddr == nil {
		return netip.Addr{}
	}
	ip, _ := netip.AddrFromSlice(a.IP())
	return ip.Unmap()
}

func system() (Inventory, error) {
	const flags = winipcfg.GAAFlagIncludeGateways | winipcfg.GAAFlagSkipAnycast | winipcfg.GAAFlagSkipMulticast | winipcfg.GAAFlagSkipDNSServer
	adapters, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, flags)
	if err != nil {
		return Inventory{}, err
	}
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_UNSPEC)
	inv := Inventory{RoutesKnown: err == nil}
	for _, a := range adapters {
		if a.OperStatus != winipcfg.IfOperStatusUp || a.IfType == winipcfg.IfTypeSoftwareLoopback {
			continue
		}
		l := Link{Name: a.FriendlyName(), DHCPv4: a.Flags&winipcfg.IPAAFlagDhcpv4Enabled != 0,
			Server4: socketIP(a.DHCPv4Server), Server6: socketIP(a.DHCPv6Server)}
		for u := a.FirstUnicastAddress; u != nil; u = u.Next {
			if u.DadState == windows.IpDadStatePreferred || u.DadState == windows.IpDadStateDeprecated {
				l.Addresses = append(l.Addresses, socketIP(u.Address))
			}
		}
		for gw := a.FirstGatewayAddress; gw != nil; gw = gw.Next {
			l.Gateways = append(l.Gateways, socketIP(gw.Address))
		}
		for i := range routes {
			r := &routes[i]
			if r.InterfaceLUID != a.LUID || r.Loopback || r.ValidLifetime == 0 {
				continue
			}
			p := r.DestinationPrefix.Prefix()
			if !p.IsValid() || p.Bits() != 0 {
				continue
			}
			if p.Addr().Is4() {
				l.Default4 = true
			} else {
				l.Default6 = true
			}
			l.Gateways = append(l.Gateways, r.NextHop.Addr())
		}
		inv.Links = append(inv.Links, l)
	}
	return inv, nil
}
