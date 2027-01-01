package portmap

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	ssdpMulticastAddr = "239.255.255.250:1900"
	maxDescBytes      = 128 << 10
)

var ssdpSearchTargets = []string{
	"urn:schemas-upnp-org:device:InternetGatewayDevice:2",
	"urn:schemas-upnp-org:device:InternetGatewayDevice:1",
	wanIP2,
	wanIP1,
	wanPPP1,
}

// Discover automatically probes the local private IPv4 gateway(s) for PCP,
// NAT-PMP, and UPnP IGD (v2, v1, WANPPPConnection:1) without manual setup.
// When routes is empty, it falls back to LAN SSDP discovery and verifies the
// discovered router is a reachable private IPv4 host.
func Discover(ctx context.Context, routes []RouteEntry) (Target, error) {
	if ctx.Err() != nil {
		return Target{}, ctx.Err()
	}
	dctx, cancel := context.WithTimeout(ctx, 2200*time.Millisecond)
	defer cancel()

	// Filter to valid private IPv4 routes, keeping default routes first.
	validRoutes := make([]RouteEntry, 0, len(routes))
	gatewayIndex := make(map[netip.Addr]int)
	for _, r := range routes {
		if !r.Local.Is4() || !r.Local.IsPrivate() || !r.Gateway.Is4() || !r.Gateway.IsPrivate() || r.Local == r.Gateway {
			continue
		}
		if _, exists := gatewayIndex[r.Gateway]; exists {
			continue
		}
		gatewayIndex[r.Gateway] = len(validRoutes)
		validRoutes = append(validRoutes, r)
	}

	type pcpResult struct {
		route  RouteEntry
		hasPCP bool
		hasPMP bool
	}
	pcpCh := make(chan []pcpResult, 1)
	go func() {
		if len(validRoutes) == 0 {
			pcpCh <- nil
			return
		}
		results := make([]pcpResult, len(validRoutes))
		var wg sync.WaitGroup
		for i, r := range validRoutes {
			wg.Add(1)
			go func(idx int, route RouteEntry) {
				defer wg.Done()
				hasPCP, hasPMP := probePCPPMP(dctx, route.Local, netip.AddrPortFrom(route.Gateway, 5351))
				results[idx] = pcpResult{route: route, hasPCP: hasPCP, hasPMP: hasPMP}
			}(i, r)
		}
		wg.Wait()
		pcpCh <- results
	}()

	upnpCh := make(chan map[netip.Addr][]UPnPService, 1)
	go func() {
		upnpCh <- discoverUPnP(dctx, validRoutes)
	}()

	pcpResults := <-pcpCh
	upnpByGateway := <-upnpCh

	// Prefer gateways listed in OS routes (default route first).
	for i, r := range validRoutes {
		var hasPCP, hasPMP bool
		if i < len(pcpResults) {
			hasPCP, hasPMP = pcpResults[i].hasPCP, pcpResults[i].hasPMP
		}
		svcs := upnpByGateway[r.Gateway]
		t := Target{
			IP:           r.Gateway,
			Local:        r.Local,
			HasPCP:       hasPCP,
			HasPMP:       hasPMP,
			UPnPServices: svcs,
		}
		if t.Available() {
			return t, nil
		}
	}

	// Fallback: accept a validated private IPv4 UPnP IGD discovered via SSDP
	// even if OS routing APIs did not report its gateway IP.
	var discoveredIPs []netip.Addr
	for ip := range upnpByGateway {
		discoveredIPs = append(discoveredIPs, ip)
	}
	slices.SortFunc(discoveredIPs, netip.Addr.Compare)
	for _, gwIP := range discoveredIPs {
		svcs := upnpByGateway[gwIP]
		if len(svcs) == 0 {
			continue
		}
		localIP, err := Route(gwIP)
		if err != nil {
			continue
		}
		t := Target{
			IP:           gwIP,
			Local:        localIP,
			UPnPServices: svcs,
		}
		// Quick check whether this SSDP-discovered gateway also speaks PCP/NAT-PMP.
		t.HasPCP, t.HasPMP = probePCPPMP(dctx, localIP, netip.AddrPortFrom(gwIP, 5351))
		if t.Available() {
			return t, nil
		}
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

func discoverUPnP(ctx context.Context, routes []RouteEntry) map[netip.Addr][]UPnPService {
	// Determine which local private IPv4 interfaces to send SSDP from.
	var locals []netip.Addr
	var unicastGateways []netip.Addr
	seenLocal := make(map[netip.Addr]bool)
	for _, r := range routes {
		if !seenLocal[r.Local] {
			seenLocal[r.Local] = true
			locals = append(locals, r.Local)
		}
		unicastGateways = append(unicastGateways, r.Gateway)
	}
	if len(locals) == 0 {
		// Unbound fallback when OS routes are unavailable.
		locals = []netip.Addr{netip.IPv4Unspecified()}
	}

	type foundLocation struct {
		local    netip.Addr
		gateway  netip.Addr
		location string
	}
	var (
		mu        sync.Mutex
		locations = make(map[string]foundLocation)
		wg        sync.WaitGroup
	)
	mcastAddr := net.UDPAddrFromAddrPort(netip.MustParseAddrPort(ssdpMulticastAddr))
	for _, localIP := range locals {
		wg.Add(1)
		go func(bindIP netip.Addr) {
			defer wg.Done()
			var targets []*net.UDPAddr
			targets = append(targets, mcastAddr)
			for _, gw := range unicastGateways {
				targets = append(targets, net.UDPAddrFromAddrPort(netip.AddrPortFrom(gw, 1900)))
			}
			found := ssdpProbe(ctx, bindIP, targets, false)
			mu.Lock()
			for loc, srcIP := range found {
				if _, ok := locations[loc]; !ok {
					local := bindIP
					if !local.IsPrivate() {
						if routed, err := Route(srcIP); err == nil {
							local = routed
						}
					}
					locations[loc] = foundLocation{local: local, gateway: srcIP, location: loc}
				}
			}
			mu.Unlock()
		}(localIP)
	}
	wg.Wait()

	if len(locations) == 0 || ctx.Err() != nil {
		return nil
	}

	out := make(map[netip.Addr][]UPnPService)
	var outMu sync.Mutex
	var fetchWG sync.WaitGroup
	for _, item := range locations {
		fetchWG.Add(1)
		go func(it foundLocation) {
			defer fetchWG.Done()
			svcs, err := fetchUPnPServices(ctx, it.local, it.gateway, it.location, false)
			if err != nil || len(svcs) == 0 {
				return
			}
			outMu.Lock()
			out[it.gateway] = mergeUPnPServices(out[it.gateway], svcs)
			outMu.Unlock()
		}(item)
	}
	fetchWG.Wait()
	return out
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

func validGatewayIP(ip netip.Addr, allowLoopback bool) bool {
	if !ip.Is4() {
		return false
	}
	return ip.IsPrivate() || (allowLoopback && ip.IsLoopback())
}

// validDeviceURL enforces strict SSRF protection: HTTP only, no credentials or
// fragments, literal private IPv4 matching the exact SSDP/gateway peer IP.
func validDeviceURL(raw string, expectedIP netip.Addr, allowLoopback, requirePath bool) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" {
		return false
	}
	if requirePath && u.Path == "" {
		return false
	}
	hostIP, err := netip.ParseAddr(u.Hostname())
	if err != nil || !validGatewayIP(hostIP, allowLoopback) || hostIP != expectedIP {
		return false
	}
	return true
}

func fetchUPnPServices(ctx context.Context, localIP, gatewayIP netip.Addr, location string, allowLoopback bool) ([]UPnPService, error) {
	if !validDeviceURL(location, gatewayIP, allowLoopback, true) {
		return nil, errResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	var dialer net.Dialer
	if localIP.IsValid() && !localIP.IsUnspecified() {
		dialer.LocalAddr = &net.TCPAddr{IP: localIP.AsSlice()}
	}
	client := http.Client{
		Timeout: 1200 * time.Millisecond,
		Transport: &http.Transport{
			DialContext:            dialer.DialContext,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 8192,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errResponse
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxDescBytes))
	if err != nil {
		return nil, err
	}
	return parseDeviceDescription(location, gatewayIP, body, allowLoopback)
}

type upnpRootXML struct {
	URLBase string        `xml:"URLBase"`
	Device  upnpDeviceXML `xml:"device"`
}

type upnpDeviceXML struct {
	Services []upnpServiceXML `xml:"serviceList>service"`
	Devices  []upnpDeviceXML  `xml:"deviceList>device"`
}

type upnpServiceXML struct {
	ServiceType string `xml:"serviceType"`
	ControlURL  string `xml:"controlURL"`
}

func parseDeviceDescription(location string, gatewayIP netip.Addr, data []byte, allowLoopback bool) ([]UPnPService, error) {
	var root upnpRootXML
	if err := xml.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	base, err := url.Parse(location)
	if err != nil {
		return nil, err
	}
	if ub := strings.TrimSpace(root.URLBase); ub != "" {
		if parsed, err := url.Parse(ub); err == nil && validDeviceURL(parsed.String(), gatewayIP, allowLoopback, false) {
			base = parsed
		}
	}

	var found []UPnPService
	var walk func(d upnpDeviceXML)
	walk = func(d upnpDeviceXML) {
		for _, s := range d.Services {
			st := strings.TrimSpace(s.ServiceType)
			if upnpServiceRank(st) == 0 {
				continue
			}
			rawCtrl := strings.TrimSpace(s.ControlURL)
			if rawCtrl == "" {
				continue
			}
			ref, err := url.Parse(rawCtrl)
			if err != nil {
				continue
			}
			resolved := base.ResolveReference(ref)
			// Re-validate the resolved control URL against the exact same gateway IP.
			if !validDeviceURL(resolved.String(), gatewayIP, allowLoopback, true) {
				continue
			}
			found = append(found, UPnPService{
				ControlURL:  resolved.String(),
				ServiceType: st,
			})
		}
		for _, sub := range d.Devices {
			walk(sub)
		}
	}
	walk(root.Device)
	return mergeUPnPServices(nil, found), nil
}

func mergeUPnPServices(existing, incoming []UPnPService) []UPnPService {
	seen := make(map[UPnPService]bool, len(existing)+len(incoming))
	out := make([]UPnPService, 0, len(existing)+len(incoming))
	for _, s := range existing {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range incoming {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b UPnPService) int {
		if c := cmp.Compare(upnpServiceRank(a.ServiceType), upnpServiceRank(b.ServiceType)); c != 0 {
			return c
		}
		return cmp.Compare(a.ControlURL, b.ControlURL)
	})
	return out
}
