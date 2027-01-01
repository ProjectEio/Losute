package discovery

import (
	"fmt"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/stun/v4"
	localstun "losute/pkg/stun"
)

func mustParseSTUNURIs(t *testing.T, raw []string) []*stun.URI {
	t.Helper()
	out := make([]*stun.URI, 0, len(raw))
	for _, s := range raw {
		u, err := stun.ParseURI(s)
		if err != nil {
			t.Fatalf("parse %q: %v", s, err)
		}
		out = append(out, u)
	}
	return out
}

func TestSTUNPoolSmallListPassThrough(t *testing.T) {
	raw := []string{"stun:192.0.2.1:3478", "stun:192.0.2.2:3478", "stun:192.0.2.3:3478"}
	pool := New(mustParseSTUNURIs(t, raw), nil)
	got := pool.ICEURLs(1)
	if len(got) != len(raw) {
		t.Fatalf("got %d URLs, want %d", len(got), len(raw))
	}
	for i, u := range got {
		if u.String() != raw[i] {
			t.Fatalf("index %d: got %q want %q", i, u.String(), raw[i])
		}
	}
	obs, idxs := pool.ObserveTargets()
	if len(obs) != len(raw) || len(idxs) != len(raw) {
		t.Fatalf("observe got %d/%d, want %d", len(obs), len(idxs), len(raw))
	}
}

func TestSTUNPoolLargeUDPSelectionAndFailover(t *testing.T) {
	uris := mustParseSTUNURIs(t, localstun.DefaultUDPServers)
	pool := New(uris, nil)

	// Initial selection must be bounded even for hundreds of servers.
	if got := pool.ICEURLs(1); len(got) != maxActiveUDPSTUN {
		t.Fatalf("ICEURLs(1) returned %d, want %d", len(got), maxActiveUDPSTUN)
	}
	if obs, _ := pool.ObserveTargets(); len(obs) != maxObserveSTUN {
		t.Fatalf("ObserveTargets returned %d, want %d", len(obs), maxObserveSTUN)
	}

	// Mark two fast servers with distinct IPs, plus one duplicate-IP server.
	pool.RecordUDP(20, netip.MustParseAddr("198.51.100.20"), 25*time.Millisecond, true)
	pool.RecordUDP(21, netip.MustParseAddr("198.51.100.20"), 30*time.Millisecond, true) // same IP as 20
	pool.RecordUDP(30, netip.MustParseAddr("198.51.100.30"), 40*time.Millisecond, true)
	pool.RecordUDP(0, netip.Addr{}, 0, false) // demote index 0

	picked := pool.ICEURLs(1)
	if len(picked) != maxActiveUDPSTUN {
		t.Fatalf("picked %d, want %d", len(picked), maxActiveUDPSTUN)
	}
	if picked[0].String() != uris[20].String() || picked[1].String() != uris[30].String() {
		t.Fatalf("expected fastest distinct-IP servers first, got %q, %q", picked[0], picked[1])
	}
	for _, u := range picked {
		if u.String() == uris[0].String() {
			t.Fatalf("failed server %q should be demoted while healthy/untried servers remain", uris[0])
		}
	}
	if pool.HealthyUDP() != 2 {
		t.Fatalf("HealthyUDP = %d, want 2", pool.HealthyUDP())
	}

	// Even if every server fails, selection must still return a non-empty fallback.
	for i := range uris {
		pool.RecordUDP(i, netip.Addr{}, 0, false)
	}
	if fallback := pool.ICEURLs(1); len(fallback) != maxActiveUDPSTUN {
		t.Fatalf("all-failed fallback returned %d, want %d", len(fallback), maxActiveUDPSTUN)
	}
}

func TestSTUNPoolTCPSelectionAndFailover(t *testing.T) {
	servers := make([]string, 10)
	for i := range servers {
		servers[i] = fmt.Sprintf("stun%d.example.org:3478", i)
	}
	pool := New(nil, servers)

	// Mark server 4 fast and healthy, fail server 0.
	pool.RecordTCP(servers[4], 45*time.Millisecond, true)
	pool.RecordTCP(servers[7], 90*time.Millisecond, true)
	pool.RecordTCP(servers[0], 0, false)

	got := pool.TCPCandidates(1, "", 4)
	if len(got) != 4 {
		t.Fatalf("got %d candidates, want 4", len(got))
	}
	if got[0] != servers[4] || got[1] != servers[7] {
		t.Fatalf("expected fastest healthy TCP servers first, got %v", got)
	}
	for _, s := range got {
		if s == servers[0] {
			t.Fatalf("failed TCP server %q should be backed off: %v", servers[0], got)
		}
	}

	// Exclude primary when selecting alternates.
	alts := pool.TCPCandidates(1, servers[4], 3)
	for _, s := range alts {
		if s == servers[4] {
			t.Fatalf("excluded primary %q appeared in alternates %v", servers[4], alts)
		}
	}
	if alts[0] != servers[7] {
		t.Fatalf("expected second healthy server as first alternate, got %v", alts)
	}
}
