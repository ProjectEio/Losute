package traversal

import (
	"net/netip"
	"slices"
	"testing"

	"losute/pkg/stun"
)

func TestPlan(t *testing.T) {
	ep := netip.MustParseAddr("198.51.100.1")
	modes := []Offer{
		{Addr: ep, Port: 40000, Mode: Single},
		{Addr: ep, Port: 40001, Mode: Stable},
		{Addr: ep, Port: 40002, Mode: Variable},
		{Addr: ep, Port: 40003, Mode: Variable, Delta: -2},
		{Addr: ep, Port: 40004, Mode: MultiExit},
	}
	// Rows are the smaller member's observation. Columns are the peer's.
	want := [][]Strategy{
		{Endpoint, Spray, Scan, Scan, Endpoint},
		{Scan, Endpoint, Scan, Scan, Endpoint},
		{Spray, Spray, Endpoint, Endpoint, Endpoint},
		{Spray, Spray, Endpoint, SeqAsc, Endpoint},
		{Endpoint, Endpoint, Endpoint, Endpoint, Endpoint},
	}
	opposite := map[Strategy]Strategy{Endpoint: Endpoint, Scan: Spray, Spray: Scan, SeqAsc: SeqDesc, SeqDesc: SeqAsc}
	for i, a := range modes {
		for j, b := range modes {
			left, right := Plan(a, b, true), Plan(b, a, false)
			expected := []Strategy{want[i][j]}
			if a.Mode == Single && b.Mode == Single {
				expected = []Strategy{Endpoint, Scan, Spray}
			}
			if !slices.Equal(left, expected) || len(right) != len(left) {
				t.Fatalf("pair %d/%d: got %v and %v, want %v on left", i, j, left, right, expected)
			}
			for k, phase := range left {
				if right[k] != opposite[phase] {
					t.Fatalf("pair %d/%d: mismatched roles %v and %v", i, j, left, right)
				}
			}
		}
	}
	for _, invalid := range []Offer{
		{}, {Addr: ep, Port: 40000}, {Addr: ep, Port: 40000, Mode: Single, Delta: 1},
		{Addr: ep, Port: 40000, Mode: Variable, Delta: -33},
	} {
		if Plan(invalid, modes[0], true) != nil || Plan(modes[1], invalid, false) != nil {
			t.Fatal("invalid observation selected a strategy")
		}
	}
}

func TestPunchClassification(t *testing.T) {
	primary := netip.MustParseAddrPort("192.0.2.1:40000")
	servers := []netip.AddrPort{netip.MustParseAddrPort("198.51.100.1:3478"), netip.MustParseAddrPort("198.51.100.2:3478")}
	for _, tc := range []struct {
		second string
		mode   Mode
		delta  int16
		label  string
	}{
		{"192.0.2.1:40000", Stable, 0, "consistent"},
		{"192.0.2.1:40002", Variable, 2, "variable-port"},
		{"192.0.2.1:52000", Variable, 0, "variable-port"},
		{"192.0.2.2:40000", MultiExit, 0, "rainbow"},
		{"", Single, 0, "single"},
	} {
		b := stun.Bindings{servers[0]: primary}
		if tc.second != "" {
			b[servers[1]] = netip.MustParseAddrPort(tc.second)
		}
		view, latest := b.Analyze(servers, nil)
		got := FromObservation(latest, view, view)
		if got.Mode != tc.mode || got.Delta != tc.delta || view.Mode != tc.label || got.Port != latest.Port() || got.Addr != latest.Addr() {
			t.Fatalf("mapping %q: %+v, offer %+v", tc.second, view, got)
		}
		if tc.delta != 0 && FromObservation(latest, view, stun.MappingView{}).Delta != 0 {
			t.Fatal("a lone difference must not be advertised as a port sequence")
		}
	}
}

func TestNetworkOfferEvidence(t *testing.T) {
	ep := netip.MustParseAddrPort("192.0.2.1:41000")
	prior := stun.MappingView{Mode: "variable-port", Pattern: "sequential", Delta: 2}
	for _, tc := range []struct {
		pattern string
		delta   int
		want    int16
	}{
		{"difference", 2, 2}, {"difference", 1, 0}, {"sequential", -2, -2}, {"incomplete", 0, 0}, {"irregular", 0, 0}, {"alternating", 0, 0}, {"single", 0, 0},
	} {
		got := FromObservation(ep, stun.MappingView{Mode: "variable-port", Pattern: tc.pattern, Delta: tc.delta}, prior)
		if got.Delta != tc.want || got.Port != ep.Port() {
			t.Fatalf("%+v: %+v", tc, got)
		}
	}
}

func TestModeAndStrategyStrings(t *testing.T) {
	for mode, want := range map[Mode]string{
		0: "", Single: "single", Stable: "stable", Variable: "variable", MultiExit: "multi-exit",
	} {
		if got := mode.String(); got != want {
			t.Errorf("Mode(%d).String() = %q, want %q", mode, got, want)
		}
	}
	for strategy, want := range map[Strategy]string{
		Endpoint: "endpoint", Scan: "scan", Spray: "spray", SeqAsc: "seq-asc", SeqDesc: "seq-desc",
	} {
		if string(strategy) != want {
			t.Errorf("strategy = %q, want %q", strategy, want)
		}
	}
}
