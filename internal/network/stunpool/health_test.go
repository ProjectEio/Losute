package stunpool

import (
	"net/netip"
	"testing"
	"time"
)

func TestSmallCatalogUsesTimingAndRecovers(t *testing.T) {
	uris := mustParseSTUNURIs(t, []string{"stun:192.0.2.1", "stun:192.0.2.2", "stun:192.0.2.3"})
	p := New(uris, []string{"a", "b", "c"})
	for i, delay := range []time.Duration{90 * time.Millisecond, 12 * time.Millisecond, 0} {
		p.RecordUDP(i, netip.MustParseAddr(uris[i].Host), delay, delay > 0)
		p.RecordTCP(p.tcp[i].addr, delay, delay > 0)
	}
	for _, round := range []int{1, 2, 8} {
		got := p.ICEURLs(round)
		if len(got) != 3 || got[0] != uris[1] || got[2] != uris[2] {
			t.Fatal("lost measured order", round, got)
		}
		if tcp := p.tcpServers(round, "", 3); tcp[0] != "b" || tcp[2] != "c" {
			t.Fatal("unexpected TCP order", tcp)
		}
	}
	p.RecordUDP(2, netip.MustParseAddr(uris[2].Host), time.Millisecond, true)
	if got := p.ICEURLs(1); got[0] != uris[2] {
		t.Fatal("recovery ignored", got)
	}
}

func TestHealthyServerTakesPrecedenceOverUntimedAndUnstable(t *testing.T) {
	now := time.Unix(300, 0)
	entries := make([]health, 3)
	entries[0].record(now, 0, true)
	for range 16 {
		entries[1].record(now, time.Millisecond, true)
		entries[1].record(now, 79*time.Millisecond, true)
		entries[2].record(now, 45*time.Millisecond, true)
	}
	var ranked ranking
	for i, h := range entries {
		ranked.add(i, h, now)
	}
	ranked.order(0, func(i int) health { return entries[i] })
	if ranked.ready[0] != 2 || ranked.ready[2] != 0 {
		t.Fatal(ranked)
	}
}
