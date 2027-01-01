package portmap

import (
	"context"
	"maps"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// Discover checks the operating system's preferred routes first. SSDP may
// also identify a reachable router missing from the routing inventory.
func Discover(ctx context.Context, routes []RouteEntry) (Target, error) {
	if err := ctx.Err(); err != nil {
		return Target{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()

	routes = distinctRoutes(routes)
	// Each probe owns one slot. Completion order must not change priority.
	targets := make([]Target, len(routes))
	var wg sync.WaitGroup
	for i, route := range routes {
		wg.Go(func() {
			targets[i] = probeGateway(ctx, route.Local, route.Gateway)
		})
	}
	services := discoverUPnP(ctx, routes)
	wg.Wait()

	for _, target := range targets {
		target.UPnPServices = services[target.IP]
		if target.Available() {
			return target, nil
		}
	}
	return fallbackGateway(ctx, services)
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

func probeGateway(ctx context.Context, local, gateway netip.Addr) Target {
	pcp, pmp := probePCPPMP(ctx, local, netip.AddrPortFrom(gateway, 5351))
	return Target{IP: gateway, Local: local, HasPCP: pcp, HasPMP: pmp}
}

func fallbackGateway(ctx context.Context, services map[netip.Addr][]UPnPService) (Target, error) {
	for _, gateway := range slices.SortedFunc(maps.Keys(services), netip.Addr.Compare) {
		if len(services[gateway]) == 0 {
			continue
		}
		local, err := Route(gateway)
		if err != nil {
			continue
		}
		target := probeGateway(ctx, local, gateway)
		target.UPnPServices = services[gateway]
		return target, nil
	}
	return Target{}, errNoGateway
}

// probePCPPMP sends lightweight, read-only probes (PCP ANNOUNCE and NAT-PMP
// external address query) without creating any port mapping on the router.
func probePCPPMP(ctx context.Context, localIP netip.Addr, gateway netip.AddrPort) (hasPCP, hasPMP bool) {
	if ctx.Err() != nil {
		return false, false
	}
	local := net.UDPAddrFromAddrPort(netip.AddrPortFrom(localIP, 0))
	c, err := net.DialUDP("udp4", local, net.UDPAddrFromAddrPort(gateway))
	if err != nil {
		return false, false
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()

	// 1. PCP ANNOUNCE (RFC 6887 §14.1): 24 bytes, version=2, opcode=0.
	announce := make([]byte, 24)
	announce[0], announce[1] = 2, 0
	ip16 := localIP.As16()
	copy(announce[8:], ip16[:])

	var buf [256]byte
	_ = c.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := c.Write(announce); err == nil {
		if n, err := c.Read(buf[:]); err == nil && n >= 8 {
			switch {
			case n >= 24 && buf[0] == 2 && buf[1] == 0x80 && buf[3] == 0:
				return true, false
			case n == 8 && buf[0] == 0 && buf[1] == 0x80 && be.Uint16(buf[2:]) == 1:
				// RFC 6887 Appendix A: NAT-PMP v0 router replied UNSUPP_VERSION.
				return checkNATPMPPublic(c, buf[:])
			}
		}
	}

	if ctx.Err() != nil {
		return false, false
	}
	// 2. Fallback direct NAT-PMP external-address query (for routers that ignore PCP v2).
	return checkNATPMPPublic(c, buf[:])
}

func checkNATPMPPublic(c *net.UDPConn, buf []byte) (bool, bool) {
	_ = c.SetDeadline(time.Now().Add(450 * time.Millisecond))
	if _, err := c.Write([]byte{0, 0}); err != nil {
		return false, false
	}
	n, err := c.Read(buf)
	if err != nil || n != 12 || buf[0] != 0 || buf[1] != 0x80 || be.Uint16(buf[2:]) != 0 {
		return false, false
	}
	extIP := netip.AddrFrom4([4]byte(buf[8:12]))
	if !publicIPv4(extIP) {
		return false, false
	}
	return false, true
}
