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

func discoverUPnP(ctx context.Context, routes []RouteEntry) map[netip.Addr]upnpService {
	locations := ssdpLocations(ctx, routes)
	if len(locations) == 0 || ctx.Err() != nil {
		return nil
	}

	out := make(map[netip.Addr]upnpService)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for url, device := range locations {
		wg.Go(func() {
			svc, ok := fetchBestUPnPService(ctx, device.local, device.gateway, url, false)
			if !ok {
				return
			}
			mu.Lock()
			if cur, exists := out[device.gateway]; !exists || betterUPnPService(svc, cur) {
				out[device.gateway] = svc
			}
			mu.Unlock()
		})
	}
	wg.Wait()
	return out
}

func ssdpLocations(ctx context.Context, routes []RouteEntry) map[string]deviceLocation {
	byLocal := make(map[netip.Addr][]netip.Addr)
	for _, r := range routes {
		byLocal[r.Local] = append(byLocal[r.Local], r.Gateway)
	}
	mcast := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ssdpMulticastAddr))
	locations := make(map[string]deviceLocation)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for local, gateways := range byLocal {
		wg.Go(func() {
			targets := make([]*net.UDPAddr, 0, 1+len(gateways))
			targets = append(targets, mcast)
			allowed := make(map[netip.Addr]bool, len(gateways))
			for _, gw := range gateways {
				allowed[gw] = true
				targets = append(targets, net.UDPAddrFromAddrPort(netip.AddrPortFrom(gw, 1900)))
			}
			found := ssdpProbe(ctx, local, targets, allowed, false)
			mu.Lock()
			defer mu.Unlock()
			for url, gateway := range found {
				if _, exists := locations[url]; !exists {
					locations[url] = deviceLocation{local: local, gateway: gateway}
				}
			}
		})
	}
	wg.Wait()
	return locations
}

func ssdpProbe(ctx context.Context, bindIP netip.Addr, targets []*net.UDPAddr, allowedGateways map[netip.Addr]bool, allowLoopback bool) map[string]netip.Addr {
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
		if !allowedGateways[srcIP] || !validGatewayIP(srcIP, allowLoopback) {
			continue
		}
		loc := parseSSDPLocation(buf[:n])
		if loc == "" || !validDeviceURL(loc, srcIP, allowLoopback, true) {
			continue
		}
		found[loc] = srcIP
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
	if !bytes.HasPrefix(packet, []byte("HTTP/")) {
		return ""
	}
	scanner := bufio.NewScanner(bytes.NewReader(packet))
	if !scanner.Scan() || !strings.Contains(scanner.Text(), " 200 ") {
		return ""
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		k, v, ok := strings.Cut(line, ":")
		if ok && strings.EqualFold(strings.TrimSpace(k), "LOCATION") {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
