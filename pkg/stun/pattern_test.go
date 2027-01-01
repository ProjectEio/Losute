package stun

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestRepeatedServerAliasPreservesQueryOrder(t *testing.T) {
	first := netip.MustParseAddrPort("192.0.2.1:3478")
	second := netip.MustParseAddrPort("192.0.2.2:3478")
	alias := netip.MustParseAddrPort("[::ffff:192.0.2.1]:3478")
	bindings := Bindings{
		first:  netip.MustParseAddrPort("198.51.100.1:4000"),
		second: netip.MustParseAddrPort("198.51.100.1:4001"),
	}
	view, latest := bindings.Analyze([]netip.AddrPort{alias, second, first}, nil)
	if view.Samples != 2 || view.Replies != 2 || latest != bindings[second] {
		t.Fatal(view, latest)
	}
}

func TestOrderedPatterns(t *testing.T) {
	for _, tc := range []struct {
		label string
		ports []uint16
		delta int
	}{
		{"unobserved", nil, 0}, {"single", []uint16{4000}, 0}, {"stable", []uint16{4000, 4000, 4000}, 0},
		{"difference", []uint16{4000, 4002}, 2}, {"sequential", []uint16{4000, 4002, 4004, 4006}, 2},
		{"sequential", []uint16{4004, 4002, 4000}, -2}, {"alternating", []uint16{4004, 4002, 4004, 4002}, 0},
		{"irregular", []uint16{4000, 4003, 4004}, 0}, {"irregular", []uint16{2000, 2020, 2015}, 0},
		{"irregular", []uint16{4000, 6000, 8000}, 0}, {"irregular", []uint16{65535, 1024, 1025}, 0},
		{"incomplete", []uint16{5000, 0, 5004, 5006}, 0},
		{"incomplete", []uint16{5000, 5002, 5004, 0}, 0},
		{"sequential", []uint16{0, 5000, 5002, 5004}, 2},
	} {
		t.Run(tc.label, func(t *testing.T) {
			var servers []netip.AddrPort
			bindings := Bindings{}
			for i, p := range tc.ports {
				dst := netip.AddrPortFrom(netip.AddrFrom4([4]byte{192, 0, 2, byte(1 + i)}), 3478)
				servers = append(servers, dst)
				if p != 0 {
					bindings[dst] = netip.AddrPortFrom(netip.MustParseAddr("198.51.100.22"), p)
				}
			}
			before := slices.Clone(servers)
			v, _ := bindings.Analyze(servers, nil)
			if v.Pattern != tc.label || v.Delta != tc.delta || v.Samples != len(bindings) || !slices.Equal(servers, before) {
				t.Fatal(v)
			}
		})
	}
}

func TestIndependentHostsAndExitChanges(t *testing.T) {
	ep := netip.MustParseAddrPort
	a, b := ep("192.0.2.1:3478"), ep("192.0.2.1:3480")
	points := Bindings{a: ep("198.51.100.2:9010"), b: ep("198.51.100.2:9011")}
	servers := []netip.AddrPort{a, b}
	if v, _ := points.Analyze(servers, nil); v.Samples != 1 || v.Mode != "single" || v.Delta != 0 || v.Pattern != "single" {
		t.Fatal(v)
	}
	previous := Bindings{b: points[b]}
	points[b] = ep("198.51.100.3:9012")
	if v, _ := points.Analyze(servers, previous); v.Pattern != "multi-exit" || v.Changes != 1 || v.Delta != 0 {
		t.Fatal(v)
	}
}

func TestObserveBothFamiliesAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		network, bind, external string
		v6                      bool
	}{
		{"udp4", "127.0.0.1:0", "198.51.100.7:5131", false},
		{"udp6", "[::1]:0", "[2001:db8::6]:5131", true},
	} {
		t.Run(tc.network, func(t *testing.T) {
			listen := func() *net.UDPConn {
				c, err := net.ListenUDP(tc.network, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(tc.bind)))
				if err != nil {
					t.Skip(err)
				}
				t.Cleanup(func() { _ = c.Close() })
				return c
			}
			client, server := listen(), listen()
			dst := server.LocalAddr().(*net.UDPAddr).AddrPort()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			finished := make(chan struct{})
			go func() {
				defer close(finished)
				var buf [512]byte
				for i := range 2 {
					n, from, err := server.ReadFromUDP(buf[:])
					if err != nil {
						return
					}
					if i == 0 {
						cancel()
						continue
					}
					tx, err := ParseBindingRequest(buf[:n])
					if err != nil {
						return
					}
					payload, _ := BuildBindingResponse(tx, net.UDPAddrFromAddrPort(netip.MustParseAddrPort(tc.external)))
					_, _ = server.WriteToUDP(payload, from)
				}
			}()
			if _, err := Observe(ctx, client, []netip.AddrPort{dst}, time.Second, tc.v6); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			got, err := Observe(t.Context(), client, []netip.AddrPort{dst}, time.Second, tc.v6)
			if err != nil || got.Bindings[dst].String() != tc.external {
				t.Fatal(err, got)
			}
			<-finished
		})
	}
}
