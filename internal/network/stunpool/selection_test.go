package stunpool

import (
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"testing"
	"time"

	"losute/pkg/stun"
)

// Each join selects ICE servers, observes UDP and measures TCP. Only
// synthetic results are recorded; no hostnames are resolved here.
func BenchmarkRoomSelection(b *testing.B) {
	urls, err := Parse(stun.DefaultUDPServers)
	if err != nil {
		b.Fatal(err)
	}
	for _, peers := range []int{1, 49} {
		b.Run(fmt.Sprintf("%d-peers", peers), func(b *testing.B) {
			pool := New(urls, stun.DefaultTCPServers)
			for i := range urls {
				ip := netip.AddrFrom4([4]byte{192, 0, 2, byte(i%204 + 1)})
				pool.RecordUDP(i, ip, time.Duration(1+i*17%138)*time.Millisecond, i%5 != 0)
			}
			for i, addr := range stun.DefaultTCPServers {
				pool.RecordTCP(addr, time.Duration(1+i*13%94)*time.Millisecond, i%3 != 0)
			}
			turn := 0
			b.ReportAllocs()
			for b.Loop() {
				i := turn % len(urls)
				pool.RecordUDP(i, netip.Addr{}, 25*time.Millisecond, turn%4 != 0)
				pool.RecordTCP(stun.DefaultTCPServers[turn%pool.TCPCount()], time.Millisecond, turn%3 != 0)
				for peer := range peers {
					pool.ICEURLs(peer + 1)
					pool.ObserveTargets()
					primary := pool.tcpServers(peer+1, "", 5)
					pool.tcpServers(peer+1, primary[0], 5)
				}
				turn++
			}
		})
	}
}

func TestCooldownRefreshAndFreshRotation(t *testing.T) {
	now := time.Unix(1234, 0)
	var entries [5]health
	entries[1].record(now, 0, false)
	entries[3].record(now.Add(time.Second), 0, false)
	entries[4].record(now, 12*time.Millisecond, true)
	var order ranking
	at := func(i int) *health { return &entries[i] }
	order.refresh(now, len(entries), at)
	if !slices.Equal(order.ready, []int{4}) || !slices.Equal(order.delayed, []int{1, 3}) {
		t.Fatal(order)
	}
	first, last := order.rotated(1)
	if !slices.Equal(first, []int{2}) || !slices.Equal(last, []int{0}) {
		t.Fatal("unmeasured services failed to rotate", first, last)
	}
	order.refresh(entries[1].backoffUntil, len(entries), at)
	if !slices.Equal(order.fresh, []int{0, 1, 2}) || !slices.Equal(order.delayed, []int{3}) {
		t.Fatal("an elapsed cooldown must invalidate the order", order)
	}
	order.refresh(entries[3].backoffUntil, len(entries), at)
	if len(order.delayed) != 0 || len(order.fresh) != 4 {
		t.Fatal(order)
	}
}

func TestConcurrentRoomSelection(t *testing.T) {
	urls, err := Parse(stun.DefaultUDPServers)
	if err != nil {
		t.Fatal(err)
	}
	pool := New(urls, stun.DefaultTCPServers)
	var wg sync.WaitGroup
	for peer := range 49 {
		wg.Go(func() {
			for gen := range 20 {
				ok := (gen+peer)%3 != 0
				ip := netip.AddrFrom4([4]byte{192, 0, 2, byte(1 + peer%5)})
				pool.RecordUDP(peer, ip, time.Duration(1+gen)*time.Millisecond, ok)
				pool.RecordTCP(stun.DefaultTCPServers[peer], time.Duration(20-gen)*time.Millisecond, ok)
				selected := pool.ICEURLs(gen)
				udp, ids := pool.ObserveTargets()
				primary := pool.tcpServers(gen, "", 5)
				fallback := pool.tcpServers(gen, primary[0], 5)
				if len(selected) != maxActiveUDPSTUN || len(udp) != maxObserveSTUN || len(fallback) != 5 || slices.Contains(fallback, primary[0]) {
					t.Error("selection lost bounded alternatives")
					return
				}
				for i, id := range ids {
					if urls[id] != udp[i] || slices.Contains(ids[:i], id) {
						t.Error("UDP selection changed after publication")
						return
					}
				}
				// No caller receives the mutable rank's backing storage.
				clear(udp)
				clear(ids)
				clear(selected)
				clear(primary)
				clear(fallback)
			}
		})
	}
	wg.Wait()
}

func TestPortChangeRetainsIndependentServerHealth(t *testing.T) {
	// Two endpoints differ only in port, and their names share a resolved
	// IP. They contribute one independent sample but may fail separately.
	uris := mustParseSTUNURIs(t, []string{"stun:slow.test:3478", "stun:alias.test:3479", "stun:fast.test:3478"})
	p := New(uris, nil)
	a := netip.MustParseAddrPort("192.0.2.8:3478")
	b := netip.MustParseAddrPort("192.0.2.8:3479")
	c := netip.MustParseAddrPort("192.0.2.1:3478")
	_, record := p.Resolve(t.Context(), testResolver{}, false)
	record(stun.Round{Bindings: stun.Bindings{a: a, b: b, c: c}, RTT: map[netip.AddrPort]time.Duration{a: time.Millisecond, b: 2 * time.Millisecond, c: 3 * time.Millisecond}})
	before := p.ICEURLs(1)
	if len(before) != 3 || before[0] != uris[0] || before[1] != uris[2] || before[2] != uris[1] || p.HealthyUDP() != 2 {
		t.Fatal("ports on one server were counted independently", before)
	}
	targets, record := p.Resolve(t.Context(), testResolver{}, false)
	if !slices.Equal(targets, []netip.AddrPort{a, c, b}) {
		t.Fatal(targets)
	}
	record(stun.Round{Bindings: stun.Bindings{b: b, c: c}, RTT: map[netip.AddrPort]time.Duration{b: time.Millisecond, c: 3 * time.Millisecond}})
	after := p.ICEURLs(1)
	if len(after) != 3 || after[0] != uris[1] || after[1] != uris[2] || after[2] != uris[0] || p.HealthyUDP() != 2 {
		t.Fatal("failed port kept priority or demoted its working alias", after)
	}
	if before[0] != uris[0] || before[2] != uris[1] {
		t.Fatal("ranking update mutated an earlier selection")
	}
}
