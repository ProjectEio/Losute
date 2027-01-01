package portmap

import (
	"bufio"
	"bytes"
	"context"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const ssdpMulticastAddr = "239.255.255.250:1900"

var ssdpSearchTargets = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	wanIP2,
	wanIP1,
	wanPPP1,
}

type deviceLocation struct {
	local, gateway netip.Addr
}

func discoverUPnP(ctx context.Context, routes []RouteEntry) map[netip.Addr][]UPnPService {
	locations := ssdpLocations(ctx, routes)
	if len(locations) == 0 || ctx.Err() != nil {
		return nil
	}

	out := make(map[netip.Addr][]UPnPService)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for url, device := range locations {
		wg.Go(func() {
			services, err := fetchUPnPServices(ctx, device.local, device.gateway, url, false)
			if err != nil || len(services) == 0 {
				return
			}
			mu.Lock()
			out[device.gateway] = mergeUPnPServices(out[device.gateway], services)
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

func ssdpLocations(ctx context.Context, routes []RouteEntry) map[string]deviceLocation {
	locals, targets := ssdpEndpoints(routes)
	locations := make(map[string]deviceLocation)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, local := range locals {
		wg.Go(func() {
			found := ssdpProbe(ctx, local, targets, false)
			mu.Lock()
			defer mu.Unlock()
			for url, gateway := range found {
				if _, exists := locations[url]; !exists {
					locations[url] = deviceLocation{local: deviceSource(local, gateway), gateway: gateway}
				}
			}
		})
	}
	wg.Wait()
	return locations
}

func ssdpEndpoints(routes []RouteEntry) ([]netip.Addr, []*net.UDPAddr) {
	var locals []netip.Addr
	seen := make(map[netip.Addr]bool)
	targets := []*net.UDPAddr{net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ssdpMulticastAddr))}
	for _, route := range routes {
		if !seen[route.Local] {
			seen[route.Local] = true
			locals = append(locals, route.Local)
		}
		targets = append(targets, net.UDPAddrFromAddrPort(netip.AddrPortFrom(route.Gateway, 1900)))
	}
	if len(locals) == 0 {
		locals = []netip.Addr{netip.IPv4Unspecified()}
	}
	return locals, targets
}

// Unbound discovery may receive a reply on any interface.
func deviceSource(local, gateway netip.Addr) netip.Addr {
	if !local.IsPrivate() {
		if routed, err := Route(gateway); err == nil {
			return routed
		}
	}
	return local
}

func ssdpProbe(ctx context.Context, bindIP netip.Addr, targets []*net.UDPAddr, allowLoopback bool) map[string]netip.Addr {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: bindIP.AsSlice(), Port: 0})
	if err != nil {
		return nil
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	for _, st := range ssdpSearchTargets {
		msg := buildSSDPRequest(st)
		for _, dst := range targets {
			_, _ = conn.WriteToUDP(msg, dst)
		}
	}

	deadline := time.Now().Add(950 * time.Millisecond)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetReadDeadline(deadline)

	found := make(map[string]netip.Addr)
	var buf [4096]byte
	for {
		n, src, err := conn.ReadFromUDP(buf[:])
		if err != nil {
			break
		}
		srcIP := src.AddrPort().Addr().Unmap()
		if !validGatewayIP(srcIP, allowLoopback) {
			continue
		}
		loc := parseSSDPLocation(buf[:n])
		if loc == "" {
			continue
		}
		if !validDeviceURL(loc, srcIP, allowLoopback, true) {
			continue
		}
		found[loc] = srcIP
		// Keep reading briefly in case multiple devices or IGDv2/v1 respond,
		// capping total distinct locations to bound work.
		if len(found) >= 8 {
			break
		}
	}
	return found
}

func buildSSDPRequest(st string) []byte {
	return []byte("M-SEARCH * HTTP/1.1\r\n" +
		"HOST: " + ssdpMulticastAddr + "\r\n" +
		"MAN: \"ssdp:discover\"\r\n" +
		"MX: 1\r\n" +
		"ST: " + st + "\r\n\r\n")
}

func parseSSDPLocation(packet []byte) string {
	// Accept standard HTTP/1.1 200 OK SSDP responses only.
	if !bytes.HasPrefix(packet, []byte("HTTP/")) {
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(packet))
	if !scanner.Scan() {
		return ""
	}
	if !strings.Contains(scanner.Text(), " 200 ") {
		return ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(k), "LOCATION") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
