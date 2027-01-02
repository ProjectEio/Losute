package route

import (
	"testing"
	"time"
)

func TestSharedBottleneckDetectAndDecouple(t *testing.T) {
	var sbd SharedBottleneck
	now := time.Unix(100, 0)

	// Phase 1: udp4 and udp6 share a fluctuating queue while wifi stays independent.
	qShared := []float64{2, 8, 15, 6, 18, 9, 22, 11, 19}
	qIndep := []float64{10, 4, 12, 14, 3, 11, 5, 16, 4}
	for i := range qShared {
		now = now.Add(ReportInterval)
		samps := []Sample{
			{Name: "udp4", Up: true, RTT: 20 + qShared[i], MinRTT: 20, Queue: qShared[i], Rate: 30e6 / 8, Delivery: 18e6 / 8},
			{Name: "udp6", Up: true, RTT: 24 + qShared[i]*0.95, MinRTT: 24, Queue: qShared[i] * 0.95, Rate: 30e6 / 8, Delivery: 18e6 / 8},
			{Name: "wifi", Up: true, RTT: 30 + qIndep[i], MinRTT: 30, Queue: qIndep[i], Rate: 25e6 / 8, Delivery: 24e6 / 8},
		}
		sbd.Observe(now, samps)
	}
	if !sbd.Coupled("udp4", "udp6") {
		t.Fatal("expected udp4 and udp6 to be detected as coupled")
	}
	if sbd.Coupled("udp4", "wifi") || sbd.Coupled("udp6", "wifi") {
		t.Fatal("independent wifi path falsely coupled")
	}

	// Verify Apply couples aggregate ceiling for udp4+udp6 while preserving wifi capacity.
	plan := Plan{
		Primary:   "udp4",
		Duplicate: true,
		Paths: []Sample{
			{Name: "udp4", Up: true, Queue: 14, Rate: 30e6 / 8, Delivery: 18e6 / 8},
			{Name: "udp6", Up: true, Queue: 13, Rate: 30e6 / 8, Delivery: 18e6 / 8},
		},
	}
	sbd.Apply(&plan)
	if plan.Duplicate {
		t.Fatal("duplication should be disabled when all paths share one bottleneck")
	}
	if plan.Ceiling <= 0 || plan.Ceiling >= 55e6/8 {
		t.Fatalf("expected coupled ceiling near ~37.8 Mbps, got %.2f Mbps", plan.Ceiling*8/1e6)
	}
	if !plan.SameBottleneck(0, 1) {
		t.Fatal("expected SameBottleneck(0, 1) to be true")
	}

	// Phase 2: decouple udp4 and udp6 with anti-correlated queues.
	for i := range 6 {
		now = now.Add(ReportInterval)
		qA := 2.0 + float64((i%2)*14)
		qB := 16.0 - float64((i%2)*14)
		sbd.Observe(now, []Sample{
			{Name: "udp4", Up: true, RTT: 20 + qA, MinRTT: 20, Queue: qA},
			{Name: "udp6", Up: true, RTT: 24 + qB, MinRTT: 24, Queue: qB},
		})
	}
	if sbd.Coupled("udp4", "udp6") {
		t.Fatal("expected udp4 and udp6 to decouple after independent queue dynamics")
	}
}
