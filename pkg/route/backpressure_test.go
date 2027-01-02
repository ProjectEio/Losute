package route

import (
	"math"
	"testing"
	"time"
)

func TestRateCapCodec(t *testing.T) {
	if EncodeRateCap(0) != 0 || DecodeRateCap(0) != 0 {
		t.Fatal("zero should round-trip as unlimited")
	}
	for _, bps := range []float64{20000, 125000, 625000, 6250000, 50000000, 200000000} {
		code := EncodeRateCap(bps)
		got := DecodeRateCap(code)
		relErr := math.Abs(got-bps) / bps
		if relErr > 0.03 {
			t.Fatalf("rate %.0f encoded=%d decoded=%.0f relErr=%.3f", bps, code, got, relErr)
		}
	}
}

func TestRelayBackpressureMultiHopAndIncast(t *testing.T) {
	now := time.Unix(100, 0)
	var r1, r2 RelayBackpressure

	// 3-hop cascade: A(1) -> R1 -> R2 -> B(4) where R2->B is 8 Mbps (1 MB/s)
	// and R1->R2 is 30 Mbps (3.75 MB/s).
	r2.ObserveForward(2, 4, true, 1e6, 12, now)
	capToR1 := r2.CapFor(2, now)
	if capToR1 <= 0 || math.Abs(capToR1-1.03e6) > 5e4 {
		t.Fatalf("R2->R1 cap=%.0f want ~1.03e6", capToR1)
	}
	// R1 receives R2's quantized 1-byte beacon and propagates it upstream to A(1)!
	r1.ObserveDownstreamCap(3, DecodeRateCap(EncodeRateCap(capToR1)), now)
	r1.ObserveForward(1, 3, false, 3.75e6, 0, now)
	capToA := r1.CapFor(1, now)
	if capToA <= 0 || capToA > 1.2e6 {
		t.Fatalf("R1->A propagated cap=%.0f want <=1.2e6", capToA)
	}

	// 5-to-1 Incast: 5 senders (slots 10..14) forward to B(20) at 20 Mbps (2.5 MB/s).
	var hub RelayBackpressure
	for s := byte(10); s < 15; s++ {
		hub.ObserveForward(s, 20, s == 14, 2.5e6, 10, now)
	}
	for s := byte(10); s < 15; s++ {
		got := hub.CapFor(s, now)
		want := (2.5e6 / 5.0) * 1.03
		if math.Abs(got-want) > 1e4 {
			t.Fatalf("sender %d fair-share cap=%.0f want %.0f", s, got, want)
		}
	}

	// Expires cleanly after bpWindow without further pressure.
	if got := hub.CapFor(10, now.Add(bpWindow+time.Millisecond)); got != 0 {
		t.Fatalf("stale backpressure did not expire: %.0f", got)
	}
}
