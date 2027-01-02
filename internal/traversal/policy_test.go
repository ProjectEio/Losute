package traversal

import (
	"net/netip"
	"testing"

	"losute/pkg/stun"
)

func TestUDPStrategy(t *testing.T) {
	epA := netip.MustParseAddr("198.51.100.1")
	epB := netip.MustParseAddr("198.51.100.2")
	cone := Offer{Addr: epA, Port: 40000, Mode: Stable}
	symRand := Offer{Addr: epB, Port: 40000, Mode: Variable, Delta: 0}
	symSeq := Offer{Addr: epB, Port: 40000, Mode: Variable, Delta: 1}
	rainbow := Offer{Addr: epB, Port: 40000, Mode: MultiExit}
	unknown := Offer{Addr: epB, Port: 40000, Mode: Unknown}

	if ChooseUDP(cone, symRand, true) != UDPBirthdayScan {
		t.Fatal("cone vs sym should scan")
	}
	if ChooseUDP(symRand, cone, true) != UDPBirthdaySpray {
		t.Fatal("sym vs cone should spray")
	}
	if ChooseUDP(cone, cone, true) != UDPEndpoint {
		t.Fatal("stable endpoints should use the original binding")
	}
	if ChooseUDP(rainbow, cone, true) != UDPEndpoint || ChooseUDP(cone, rainbow, true) != UDPEndpoint {
		t.Fatal("multi-exit peers should try their exchanged endpoints")
	}
	if ChooseUDP(symRand, symRand, true) != UDPEndpoint || ChooseUDP(symSeq, symRand, true) != UDPEndpoint {
		t.Fatal("irregular peers should still attempt a paired rendezvous")
	}
	if ChooseUDP(symSeq, symSeq, true) != UDPSeqDiagAsc || ChooseUDP(symSeq, symSeq, false) != UDPSeqDiagDesc {
		t.Fatal("seq sym vs seq sym should use opposite diagonals")
	}
	if ChooseUDP(unknown, unknown, true) != UDPFallbackBoth {
		t.Fatal("unknown vs unknown should use two-half-round fallback")
	}
}

func TestTCPPunchStrategyAndClassification(t *testing.T) {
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
		{"", Unknown, 0, "single"},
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

	a := netip.MustParseAddr("1.1.1.1")
	b := netip.MustParseAddr("1.0.0.1")
	cone := Offer{Addr: a, Port: 40000, Mode: Stable}
	coneB := Offer{Addr: b, Port: 40000, Mode: Stable}
	symRand := Offer{Addr: b, Port: 40000, Mode: Variable}
	symSeqA := Offer{Addr: a, Port: 40000, Mode: Variable, Delta: 1}
	symSeqB := Offer{Addr: b, Port: 40000, Mode: Variable, Delta: 1}
	unk := Offer{Addr: b, Port: 40000, Mode: Unknown}
	rainbow := Offer{Addr: b, Port: 40000, Mode: MultiExit}

	if ChooseTCP(cone, coneB, true) != TCPDirect {
		t.Fatal("cone vs cone must use direct")
	}
	if ChooseTCP(cone, symRand, true) != TCPScan {
		t.Fatal("cone vs sym must scan")
	}
	if ChooseTCP(symRand, cone, true) != TCPSpray {
		t.Fatal("sym vs cone must spray")
	}
	if ChooseTCP(symSeqA, symSeqB, true) != TCPSeqDiagAsc ||
		ChooseTCP(symSeqA, symSeqB, false) != TCPSeqDiagDesc {
		t.Fatal("sym-seq vs sym-seq must use opposite diagonals")
	}
	if ChooseTCP(symSeqA, symRand, true) != TCPRetryEndpoint {
		t.Fatal("irregular local ports should retain the paired fallback")
	}
	if ChooseTCP(cone, unk, true) != TCPDirectThenScan {
		t.Fatal("cone vs unknown should direct then scan")
	}
	if ChooseTCP(symSeqA, unk, true) != TCPDirectThenSpray {
		t.Fatal("sym vs unknown should direct then spray")
	}
	if ChooseTCP(unk, unk, true) != TCPFallbackBoth {
		t.Fatal("unknown vs unknown should use fallback both")
	}
	if ChooseTCP(cone, rainbow, true) != TCPRetryEndpoint {
		t.Fatal("multi-exit peers must retain the paired fallback")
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

func TestPolicyStringRepresentations(t *testing.T) {
	for mode, want := range map[Mode]string{
		Unknown:   "unknown",
		Stable:    "stable",
		Variable:  "variable",
		MultiExit: "multi-exit",
		Mode(99):  "unknown",
	} {
		if got := mode.String(); got != want {
			t.Errorf("Mode(%d).String() = %q, want %q", mode, got, want)
		}
	}
	for strategy, want := range map[UDPStrategy]string{
		UDPSkip:          "skip",
		UDPEndpoint:      "endpoint",
		UDPBirthdayScan:  "birthday-scan",
		UDPBirthdaySpray: "birthday-spray",
		UDPSeqDiagAsc:    "seq-asc",
		UDPSeqDiagDesc:   "seq-desc",
		UDPFallbackBoth:  "fallback-both",
	} {
		if got := strategy.String(); got != want {
			t.Errorf("UDPStrategy(%d).String() = %q, want %q", strategy, got, want)
		}
	}
	for strategy, want := range map[TCPStrategy]string{
		TCPDirect:          "direct",
		TCPRetryEndpoint:   "retry-endpoint",
		TCPScan:            "scan",
		TCPSpray:           "spray",
		TCPSeqDiagAsc:      "seq-asc",
		TCPSeqDiagDesc:     "seq-desc",
		TCPDirectThenScan:  "direct-then-scan",
		TCPDirectThenSpray: "direct-then-spray",
		TCPFallbackBoth:    "fallback-both",
	} {
		if got := strategy.String(); got != want {
			t.Errorf("TCPStrategy(%d).String() = %q, want %q", strategy, got, want)
		}
	}
}
