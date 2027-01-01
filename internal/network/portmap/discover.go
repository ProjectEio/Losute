package portmap

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Discover probes the operating system's private IPv4 gateway routes in order
// and selects one deterministic protocol per gateway:
// PCP > NAT-PMP > UPnP (WANIPConnection:2 > WANIPConnection:1 > WANPPPConnection:1).
func Discover(ctx context.Context, routes []RouteEntry) (Target, error) {
	if err := ctx.Err(); err != nil {
		return Target{}, err
	}
	routes = distinctRoutes(routes)
	if len(routes) == 0 {
		return Target{}, errNoGateway
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	// Each probe owns one slot. Completion order must not change priority.
	protocols := make([]Protocol, len(routes))
	var wg sync.WaitGroup
	for i, route := range routes {
		wg.Go(func() {
			protocols[i] = probePCPPMP(ctx, route.Local, netip.AddrPortFrom(route.Gateway, 5351))
		})
	}
	services := discoverUPnP(ctx, routes)
	wg.Wait()

	for i, route := range routes {
		if proto := protocols[i]; proto != ProtocolNone {
			return Target{
				IP:       route.Gateway,
				Local:    route.Local,
				Protocol: proto,
			}, nil
		}
		if svc, ok := services[route.Gateway]; ok {
			return Target{
				IP:          route.Gateway,
				Local:       route.Local,
				Protocol:    ProtocolUPnP,
				ControlURL:  svc.ControlURL,
				ServiceType: svc.ServiceType,
			}, nil
		}
	}
	return Target{}, errNoGateway
}

// A gateway can appear on multiple links. Keep the first valid local
// address in the order supplied by the network snapshot.
func distinctRoutes(routes []RouteEntry) []RouteEntry {
	out := make([]RouteEntry, 0, len(routes))
	seen := make(map[netip.Addr]bool)
	for _, r := range routes {
		if !validGatewayIP(r.Local, false) || !validGatewayIP(r.Gateway, false) || r.Local == r.Gateway || seen[r.Gateway] {
			continue
		}
		seen[r.Gateway] = true
		out = append(out, r)
	}
	return out
}

// probePCPPMP sends one read-only PCP ANNOUNCE (RFC 6887 §14.1).
// Per RFC 6887 Appendix A, a NAT-PMP v0 gateway replies UNSUPP_VERSION,
// which triggers a single read-only NAT-PMP public-IP check.
func probePCPPMP(ctx context.Context, localIP netip.Addr, gateway netip.AddrPort) Protocol {
	if ctx.Err() != nil {
		return ProtocolNone
	}
	local := net.UDPAddrFromAddrPort(netip.AddrPortFrom(localIP, 0))
	c, err := net.DialUDP("udp4", local, net.UDPAddrFromAddrPort(gateway))
	if err != nil {
		return ProtocolNone
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	announce := make([]byte, 24)
	announce[0], announce[1] = 2, 0
	ip16 := localIP.As16()
	copy(announce[8:], ip16[:])

	var buf [256]byte
	_ = c.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := c.Write(announce); err != nil {
		return ProtocolNone
	}
	n, err := c.Read(buf[:])
	if err != nil || n < 8 {
		return ProtocolNone
	}
	switch {
	case n >= 24 && buf[0] == 2 && buf[1] == 0x80 && buf[3] == 0:
		return ProtocolPCP
	case n == 8 && buf[0] == 0 && buf[1] == 0x80 && be.Uint16(buf[2:]) == 1:
		return checkNATPMPPublic(c, buf[:])
	default:
		return ProtocolNone
	}
}

func checkNATPMPPublic(c *net.UDPConn, buf []byte) Protocol {
	_ = c.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := c.Write([]byte{0, 0}); err != nil {
		return ProtocolNone
	}
	n, err := c.Read(buf)
	if err != nil || n != 12 || buf[0] != 0 || buf[1] != 0x80 || be.Uint16(buf[2:]) != 0 {
		return ProtocolNone
	}
	if !publicIPv4(netip.AddrFrom4([4]byte(buf[8:12]))) {
		return ProtocolNone
	}
	return ProtocolNATPMP
}
