package discovery

import (
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/pion/stun/v4"
)

// Parse validates configured endpoints without executing DNS or opening
// sockets. Nothing is taken from other members.
func Parse(raw []string) ([]*stun.URI, error) {
	urls := make([]*stun.URI, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, text := range raw {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		u, err := stun.ParseURI(text)
		if err != nil || u.Scheme != stun.SchemeTypeSTUN || u.Host == "" || u.Port < 1 || u.Port > 65535 {
			return nil, fmt.Errorf("仅允许有效的 stun: 地址 · %s", text)
		}
		key := strings.ToLower(u.String())
		if !seen[key] {
			seen[key] = true
			urls = append(urls, u)
		}
	}
	return urls, nil
}

func address(u *stun.URI) string { return net.JoinHostPort(u.Host, strconv.Itoa(u.Port)) }

// Allow an explicitly configured local test service, but do not turn an
// arbitrary name resolving to loopback into a local probe.
func usableServer(host string, ip netip.Addr, ipv6 bool) bool {
	if !ip.IsValid() || ip.Is6() != ipv6 {
		return false
	}
	if ip.IsLoopback() {
		literal, _ := netip.ParseAddr(host)
		return literal.Unmap() == ip || strings.EqualFold(strings.TrimSuffix(host, "."), "localhost")
	}
	return ip.IsGlobalUnicast()
}

// ForFamily excludes opposite-family literals and public services when the
// OS has confirmed there is no default route. A configured LAN server may
// still be reachable on a directly attached subnet.
func ForFamily(udp, tcp []*stun.URI, ipv6, public bool) *Pool {
	usable := func(host string) bool {
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			return usableServer(host, ip, ipv6) && (public || ip.IsPrivate() || ip.IsLoopback())
		}
		host = strings.TrimSuffix(strings.ToLower(host), ".")
		return public || host == "localhost" || strings.HasSuffix(host, ".local")
	}
	var urls []*stun.URI
	for _, u := range udp {
		if usable(u.Host) {
			urls = append(urls, u)
		}
	}
	var servers []string
	for _, u := range tcp {
		if usable(u.Host) {
			servers = append(servers, address(u))
		}
	}
	return New(urls, servers)
}
