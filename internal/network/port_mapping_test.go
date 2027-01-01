package network

import (
	"net/netip"
	"testing"
	"time"

	"losute/internal/network/inventory"
	"losute/internal/network/stunpool"
	"losute/pkg/stun"
)

func TestPortPreservationIsProtocolBoundAndExpires(t *testing.T) {
	now := time.Unix(100, 0)
	plan := NewPlan(t.Context(), inventory.Snapshot{}, stunpool.New(nil, nil), stunpool.New(nil, nil), false)
	defer plan.Stop()
	local := netip.MustParseAddrPort("10.0.0.8:45000")
	mapped := netip.MustParseAddrPort("198.51.100.2:45000")
	view := stun.MappingView{Mode: "consistent", Replies: 3, Samples: 3, Exits: 1}
	if !plan.UDP.Record(now, view, local, mapped) {
		t.Fatal("missing UDP observation")
	}
	if _, pub := plan.TCP.Current(now); pub.IsValid() {
		t.Fatal("UDP observation used as TCP evidence")
	}
	plan.UDP.Record(now, stun.MappingView{}, local, netip.AddrPort{})
	if _, pub := plan.UDP.Current(now); pub != mapped.Addr() {
		t.Fatal("missing reply erased a valid observation")
	}
	if _, pub := plan.UDP.Current(now.Add(2 * stunpool.IdleInterval)); pub.IsValid() {
		t.Fatal("stale mapping still in use")
	}
	for _, change := range []string{"198.51.100.2:45001", "100.64.0.3:45000", "10.1.0.2:45000"} {
		plan.UDP.Record(now, view, local, mapped)
		plan.UDP.Record(now, view, local, netip.MustParseAddrPort(change))
		if _, pub := plan.UDP.Current(now); pub.IsValid() {
			t.Fatal("conflicting evidence ignored", change)
		}
	}
}
