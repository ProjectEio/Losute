package stunpool

import (
	"context"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"losute/pkg/stun"
)

// A pending idle observation must wake on the first member and keep its
// source socket. This test never uses DNS outside the local machine.
func TestWatchUDPRecheckAndCancellation(t *testing.T) {
	for _, addr := range []string{"127.0.0.1", "::1"} {
		t.Run(addr, func(t *testing.T) {
			ip := net.ParseIP(addr)
			v6 := ip.To4() == nil
			network := "udp4"
			mapped := net.ParseIP("198.51.100.5")
			if v6 {
				network = "udp6"
				mapped = net.ParseIP("2001:db8::5")
			}
			srv, err := net.ListenUDP(network, &net.UDPAddr{IP: ip})
			if err != nil {
				t.Skipf("no loopback: %v", err)
			}
			defer srv.Close()
			serviceDone := make(chan struct{})
			go func() {
				defer close(serviceDone)
				var buf [512]byte
				for round := range 2 {
					n, src, err := srv.ReadFromUDP(buf[:])
					if err != nil {
						return
					}
					tx, err := stun.ParseBindingRequest(buf[:n])
					if err != nil {
						return
					}
					data, err := stun.BuildBindingResponse(tx, &net.UDPAddr{IP: mapped, Port: 44000 + round})
					if err != nil {
						return
					}
					if _, err := srv.WriteToUDP(data, src); err != nil {
						return
					}
				}
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			uris := mustParseSTUNURIs(t, []string{"stun:" + srv.LocalAddr().String()})
			pool := ForFamily(uris, nil, v6, false)
			recheck := make(chan struct{}, 1)
			var opened atomic.Int32
			m := Monitor{
				IPv6: v6, Recheck: recheck, Idle: func() bool { return true },
				Open: func(ipv6 bool) (net.PacketConn, error) {
					opened.Add(1)
					if ipv6 != v6 {
						t.Error("monitor opened the wrong family")
					}
					return net.ListenUDP(network, &net.UDPAddr{IP: ip})
				},
			}
			updates := make(chan Observation, 2)
			stopped := make(chan struct{})
			go func() {
				defer close(stopped)
				pool.WatchUDP(ctx, m, func(obs Observation) { updates <- obs })
			}()
			for round := range 2 {
				select {
				case <-ctx.Done():
					t.Fatal("monitor ignored recheck")
				case obs := <-updates:
					view := obs.View
					if view.Changes != round || view.Pattern != "single" || view.Replies != 1 || obs.Local.Port() == 0 || !obs.Latest.IsValid() {
						t.Fatalf("round %d: %+v", round, obs)
					}
				}
				if round == 0 {
					recheck <- struct{}{}
				}
			}
			cancel()
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("cancel did not release UDP monitor")
			}
			if opened.Load() != 1 {
				t.Fatal("socket changed without a rebind")
			}
			<-serviceDone
		})
	}
}

func TestWatchTCPClosesOnCancel(t *testing.T) {
	mapped := netip.MustParseAddrPort("198.51.100.7:44444")
	server, _ := tcpService(t, "127.0.0.1", mapped)
	p := New(nil, []string{server})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	updates := 0
	p.WatchTCP(ctx, false, netip.AddrPort.IsValid, func(m Measurement) {
		updates++
		if m.View.Pattern != "single" || m.View.Replies != 1 || !m.Local.IsValid() || m.Latest != mapped {
			t.Error(m)
		}
		cancel()
	})
	if updates != 1 || ctx.Err() != context.Canceled {
		t.Fatal(updates, ctx.Err())
	}
}

func TestStableMappingOrderAcrossRTTChanges(t *testing.T) {
	a := netip.MustParseAddrPort("192.0.2.1:3478")
	b := netip.MustParseAddrPort("192.0.2.2:3478")
	c := netip.MustParseAddrPort("192.0.2.2:3479")
	mapped := stun.Bindings{
		a: netip.MustParseAddrPort("198.51.100.1:4000"),
		b: netip.MustParseAddrPort("198.51.100.1:4001"),
	}
	last := Observation{order: []netip.AddrPort{a, b}, bindings: mapped}
	order := last.sampleOrder([]netip.AddrPort{b, a})
	view, latest := mapped.Analyze(order, last.bindings)
	if view.Delta != 1 || latest != mapped[b] || view.Changes != 0 {
		t.Fatal("RTT reversed an unchanged mapping", view)
	}
	if got := last.sampleOrder([]netip.AddrPort{c, a}); got[0] != c {
		t.Fatal("kept an obsolete endpoint")
	}
	if got := (Observation{}).sampleOrder([]netip.AddrPort{b, a}); got[0] != b {
		t.Fatal("ignored fresh socket order")
	}
}
