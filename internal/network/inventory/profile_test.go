package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func ips(input ...string) []netip.Addr {
	var addresses []netip.Addr
	for _, s := range input {
		addresses = append(addresses, netip.MustParseAddr(s))
	}
	return addresses
}

func TestCapabilitiesAndPrivacy(t *testing.T) {
	raw := Inventory{RoutesKnown: true, Links: []Link{
		{Name: "lan", Addresses: ips("192.168.10.44", "fd20::2", "fe80::2", "::ffff:192.168.10.44"),
			Gateways: ips("192.168.10.1", "192.168.10.1", "fe80::1%12", "::", "127.0.0.1"), Default4: true,
			Server4: netip.MustParseAddr("192.168.10.12")},
		{Name: "Losute-66", Addresses: ips("10.0.66.4"), Default6: true, Gateways: ips("10.0.66.1")},
		{Name: "empty", Addresses: ips("::1", "127.0.0.1", "fe80::10", "169.254.1.1"), Default6: true},
	}}
	s := summarize(raw)
	if !s.IPv4.Available || !s.IPv6.Available || !s.PublicRoute(false) || s.PublicRoute(true) {
		t.Fatal(s.Summary)
	}
	if s.IPv4.Gateways != 1 || s.IPv6.Gateways != 1 || s.IPv4.DHCPServers != 1 || s.DHCPGateways != 1 || len(s.links) != 1 {
		t.Fatal(s.Summary)
	}
	data, _ := json.Marshal(s)
	if strings.Contains(string(data), "192.168") || strings.Contains(string(data), "fe80") || strings.Contains(string(data), "lan") {
		t.Fatalf("private inventory leaked: %s", data)
	}
	raw.Links[0].Gateways = ips("fe80::1", "192.168.10.1")
	if !s.Equal(summarize(raw)) {
		t.Fatal("order or alias alone was treated as a network change")
	}
	raw.Links[0].Addresses = ips("192.168.10.88", "fd20::2")
	if s.Equal(summarize(raw)) {
		t.Fatal("DHCP address change was missed")
	}
	gws := s.PrivateIPv4Gateways()
	if len(gws) != 1 || gws[0].Local != netip.MustParseAddr("192.168.10.44") || gws[0].Gateway != netip.MustParseAddr("192.168.10.1") || !gws[0].Default {
		t.Fatalf("unexpected private gateways: %+v", gws)
	}
}

func TestPrivateIPv4PrefersDefaultLinkAndKeepsGatewaysLocal(t *testing.T) {
	secondary := Link{Name: "a", Addresses: ips("10.1.1.2"), Gateways: ips("10.1.1.1")}
	primary := Link{Name: "z", Default4: true, Addresses: ips("192.168.1.2", "fd00::2"),
		Gateways: ips("192.168.1.1", "192.168.1.2", "fd00::1")}
	s := summarize(Inventory{Links: []Link{secondary, primary, secondary}})
	want := []GatewayRoute{
		{Local: netip.MustParseAddr("192.168.1.2"), Gateway: netip.MustParseAddr("192.168.1.1"), Default: true},
		{Local: netip.MustParseAddr("10.1.1.2"), Gateway: netip.MustParseAddr("10.1.1.1")},
	}
	if got := s.PrivateIPv4Gateways(); !slices.Equal(got, want) {
		t.Fatalf("got routes %v, want %v", got, want)
	}
}

func TestWildcardSourceRequiresUnambiguousRouting(t *testing.T) {
	a := Link{Name: "a", Addresses: ips("192.168.1.2")}
	b := Link{Name: "b", Addresses: ips("10.1.0.2")}
	choose := func() netip.Addr { return summarize(Inventory{Links: []Link{a, b}}).PrivateSource() }
	if choose().IsValid() {
		t.Fatal("arbitrary address chosen when routes are unknown")
	}
	b.Default4 = true
	if choose() != b.Addresses[0] {
		t.Fatal("default route ignored")
	}
	a.Default4 = true
	if choose().IsValid() {
		t.Fatal("two default routes were treated as one")
	}
	a.Default4 = false
	b.Addresses = ips("192.0.2.1")
	if choose().IsValid() {
		t.Fatal("a public default inherited a private LAN address")
	}
}

func TestCellularAndIncompleteObservation(t *testing.T) {
	if !(Summary{}).PublicRoute(true) || !(Summary{Known: true}).PublicRoute(false) {
		t.Fatal("unknown routes disabled ICE")
	}
	inv := Inventory{RoutesKnown: true, Links: []Link{{Name: "cell", Addresses: ips("2001:db8:1::1"), Default6: true}}}
	inv.supplementRoutes(func(v6 bool) netip.Addr {
		if v6 {
			t.Fatal("re-probed an existing family")
		}
		return netip.MustParseAddr("192.0.0.4")
	})
	s := summarize(inv)
	if !s.IPv4.DefaultRoute || !s.IPv6.DefaultRoute || s.IPv4.Gateways != 0 || s.DHCPGateways != 0 {
		t.Fatal(s.Summary)
	}
	inv, err := FromAndroid([]byte(`{"Links":[],"LAN":["192.168.43.1/24"]}`))
	if err != nil || len(inv.LAN) != 1 || inv.LAN[0].String() != "192.168.43.1/24" || summarize(inv).Equal(summarize(Inventory{})) {
		t.Fatal("hotspot address missing from local network snapshot", inv, err)
	}
	if _, err := FromAndroid([]byte("not JSON")); err == nil {
		t.Fatal("malformed Android snapshot accepted")
	}
	if _, err := FromAndroid([]byte(`{"Links":[{"Addresses":["invalid"]}]}`)); err == nil {
		t.Fatal("bad link accepted")
	}
	if _, err := FromAndroid([]byte(`{"Links":[{"Addresses":["192.168.2.4","2001:db8::4"],"Default4":true,"Default6":true,"Gateways":["fe80::1%eth0"],"Server4":"192.168.2.9"}],"RoutesKnown":true}`)); err != nil {
		t.Fatal(err)
	}
	if Capture(func() (Inventory, error) { return Inventory{}, errors.New("denied") }).RoutesKnown {
		t.Fatal("guessed default route after failure")
	}
}

func TestRouteSourceMatchesAddressFamily(t *testing.T) {
	inv := Inventory{Links: []Link{{
		Name: "dual", Addresses: ips("::ffff:192.168.2.4", "2001:db8::1"),
		Default6: true, Server6: netip.MustParseAddr("::ffff:192.168.2.1"),
	}}}
	inv.supplementRoutes(func(v6 bool) netip.Addr {
		if v6 {
			t.Fatal("an existing default route was probed again")
		}
		return netip.MustParseAddr("192.168.2.4")
	})
	s := summarize(inv)
	if len(s.links) != 1 || !s.IPv4.DefaultRoute || !s.IPv6.DefaultRoute || s.IPv6.DHCPServers != 0 {
		t.Fatal(s.Summary)
	}
}

func TestSystemSnapshot(t *testing.T) {
	inv, err := system()
	if err != nil {
		t.Skipf("platform collection unavailable: %v", err)
	}
	s := summarize(inv)
	t.Logf("local capability summary: %+v", s.Summary)
	for _, f := range []Family{s.IPv4, s.IPv6} {
		if f.DefaultRoute && !f.Available {
			t.Fatal("default route without source")
		}
	}
}

func TestAllowHostIPExcludesNonDefaultPublicAddresses(t *testing.T) {
	if !(Snapshot{}).AllowHostIP(netip.MustParseAddr("2.0.0.1")) {
		t.Fatal("unknown routing table should stay permissive")
	}
	s := summarize(Inventory{
		RoutesKnown: true,
		Links: []Link{
			{Name: "wlan", Addresses: ips("192.168.1.15", "2409:8a02::1"), Gateways: ips("192.168.1.1"), Default4: true, Default6: true},
			{Name: "vpn", Addresses: ips("2.0.0.1", "fd0a::1", "2001:db8::2")},
			{Name: "lan2", Addresses: ips("10.10.0.5")},
		},
	})
	for addr, want := range map[string]bool{
		"192.168.1.15":   true,
		"10.10.0.5":      true,
		"2.0.0.1":        false,
		"::ffff:2.0.0.1": false,
		"2409:8a02::1":   true,
		"2001:db8::2":    false,
		"fd0a::1":        true,
		"fe80::1":        false,
	} {
		if got := s.AllowHostIP(netip.MustParseAddr(addr)); got != want {
			t.Errorf("AllowHostIP(%s) = %v, want %v", addr, got, want)
		}
	}
	onlyNonDefault := summarize(Inventory{
		RoutesKnown: true,
		Links:       []Link{{Name: "vpn", Addresses: ips("2.0.0.1")}},
	})
	if !onlyNonDefault.AllowHostIP(netip.MustParseAddr("2.0.0.1")) {
		t.Fatal("family without any default route should keep its candidate")
	}
}

func TestWatchExitsOnCancel(t *testing.T) {
	canceled, stop := context.WithCancel(t.Context())
	stop()
	Watch(canceled, func() {})
	Watch(t.Context(), nil)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		Watch(ctx, func() {})
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Watch did not stop after context cancellation")
	}
}
