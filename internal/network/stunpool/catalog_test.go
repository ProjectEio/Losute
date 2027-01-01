package stunpool

import (
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"losute/pkg/stun"
)

func TestCatalogFamilyAndRoute(t *testing.T) {
	uris, err := Parse([]string{"", "stun:192.0.2.1:3478", "stun:[2001:db8::42]:3478", "stun:gateway.local", "stun:example.org", "stun:EXAMPLE.ORG:3478", "stun:10.0.0.2", "stun:127.0.0.1", "stun:[::1]:3478", "stun:0.0.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		v6, route bool
		n         int
	}{{false, true, 5}, {true, true, 4}, {false, false, 3}, {true, false, 2}} {
		p := ForFamily(uris, uris, tc.v6, tc.route)
		if p.UDPCount() != tc.n || p.TCPCount() != tc.n {
			t.Errorf("%+v got %v", tc, p.tcpServers(1, "", 10))
		}
	}
	for _, uri := range []string{"http://example.org", "turn:example.org", "stun:example.org:0", "stun:example.org:65536", "stun:"} {
		if _, err := Parse([]string{uri}); err == nil {
			t.Errorf("accepted %q", uri)
		}
	}
}

type testResolver struct{}

func (testResolver) ResolveUDPAddr(network, endpoint string) (*net.UDPAddr, error) {
	host, _, _ := net.SplitHostPort(endpoint)
	if host == "slow.test" {
		time.Sleep(25 * time.Millisecond)
	}
	var ip string
	switch host {
	case "slow.test", "alias.test":
		ip = "192.0.2.8"
		if network == "udp6" {
			ip = "2001:db8::8"
		}
	case "fast.test":
		ip = "192.0.2.1"
		if network == "udp6" {
			ip = "2001:db8::1"
		}
	case "wrong.test":
		ip = "2001:db8::2"
		if network == "udp6" {
			ip = "192.0.2.2"
		}
	case "local.test":
		ip = "127.0.0.1"
		if network == "udp6" {
			ip = "::1"
		}
	default:
		return nil, errors.New("no record")
	}
	return &net.UDPAddr{IP: net.ParseIP(ip), Port: 3478}, nil
}

func TestResolveOrderAndFamily(t *testing.T) {
	urls := mustParseSTUNURIs(t, []string{"stun:slow.test", "stun:fast.test", "stun:alias.test", "stun:wrong.test", "stun:missing.test", "stun:local.test"})
	for _, v6 := range []bool{false, true} {
		p := ForFamily(urls, nil, v6, true)
		servers, record := p.Resolve(t.Context(), testResolver{}, v6)
		ep := netip.MustParseAddrPort
		want := []netip.AddrPort{ep("192.0.2.8:3478"), ep("192.0.2.1:3478")}
		if v6 {
			want = []netip.AddrPort{ep("[2001:db8::8]:3478"), ep("[2001:db8::1]:3478")}
		}
		if !slices.Equal(servers, want) {
			t.Fatalf("ordered %v, want %v", servers, want)
		}
		record(stun.Round{Bindings: stun.Bindings{servers[0]: servers[0]}, RTT: map[netip.AddrPort]time.Duration{servers[0]: time.Millisecond}})
		if p.HealthyUDP() != 1 {
			t.Fatal("health includes alias or invalid host")
		}
	}
}
