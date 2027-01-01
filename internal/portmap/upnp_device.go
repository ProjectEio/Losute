package portmap

import (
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
	"time"
)

const maxDescBytes = 128 << 10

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

// Both description and control requests must stay on the validated local
// gateway. Bind to its interface and disable proxies and redirects.
func gatewayClient(localIP netip.Addr, timeout time.Duration) *http.Client {
	var dialer net.Dialer
	if localIP.IsValid() && !localIP.IsUnspecified() {
		dialer.LocalAddr = &net.TCPAddr{IP: localIP.AsSlice()}
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			DialContext:            dialer.DialContext,
			DisableKeepAlives:      true,
			MaxResponseHeaderBytes: 8192,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func fetchUPnPServices(ctx context.Context, localIP, gatewayIP netip.Addr, location string, allowLoopback bool) ([]UPnPService, error) {
	if !validDeviceURL(location, gatewayIP, allowLoopback, true) {
		return nil, errResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, err
	}
	client := gatewayClient(localIP, 1200*time.Millisecond)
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
	for _, group := range [][]UPnPService{existing, incoming} {
		for _, service := range group {
			if !seen[service] {
				seen[service] = true
				out = append(out, service)
			}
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
