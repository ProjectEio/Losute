package route

import (
	"testing"
	"time"
)

// Continuous-traffic asymmetric propagation handover (forward +35ms, reverse +5ms)
// must be causally distinguished by PROBE_RTT, recalibrate floorOffset & MinRTT,
// restore throughput, and snap back down immediately when the route returns to low OWD.
func TestProbeRTTAsymmetricHandoverCalibration(t *testing.T) {
	var c Controller
	now := time.Unix(100, 0)
	base := Sample{Name: "udp4", Up: true, RTT: 24, MinRTT: 24, Jitter: 2}
	// Ramp up on initial 12ms+12ms route.
	for range 12 {
		now = now.Add(ReportInterval)
		sentBytes := int(min(c.rate, 5e6) * ReportInterval.Seconds())
		if sentBytes < 1200 {
			sentBytes = int(InitialRate * ReportInterval.Seconds())
		}
		c.Sent(now, sentBytes)
		c.Feedback(now, base, Report{Delivery: float64(sentBytes) / ReportInterval.Seconds()}, 0)
	}
	preRate := c.rate
	if preRate < 1e6 {
		t.Fatalf("setup rate too low: %.0f", preRate)
	}

	// Asymmetric handover: forward jumps +35ms (12->47ms), reverse +5ms (12->17ms),
	// so RTT jumps 24->64ms (+40ms) while raw Standing jumps 0->35ms and stays flat.
	shifted := Sample{Name: "udp4", Up: true, RTT: 64, MinRTT: 24, Jitter: 2}
	for range 15 {
		now = now.Add(ReportInterval)
		send := min(c.rate, 5e6)
		c.Sent(now, int(send*ReportInterval.Seconds()))
		c.Feedback(now, shifted, Report{Delivery: send, Queue: 35, Standing: 35}, 0)
	}
	if c.calibration.standingFloor < 25 || c.CalibratedMinRTT() < 55 {
		t.Fatalf("PROBE_RTT failed to calibrate asymmetric handover: floorOffset=%.1f calMinRTT=%.1f", c.calibration.standingFloor, c.CalibratedMinRTT())
	}
	if c.rate < preRate*.5 {
		t.Fatalf("rate stayed collapsed after asymmetric calibration: pre=%.0f post=%.0f", preRate, c.rate)
	}

	// Route returns to original 12ms+12ms: floorOffset & rttFloor snap back down immediately.
	now = now.Add(ReportInterval)
	c.Sent(now, int(c.rate*ReportInterval.Seconds()))
	v := c.Feedback(now, base, Report{Delivery: c.rate, Queue: 0, Standing: 0}, 0)
	if c.calibration.standingFloor != 0 || v.MinRTT > 24.5 {
		t.Fatalf("floors did not snap back down on route improvement: floorOffset=%.1f minRTT=%.1f", c.calibration.standingFloor, v.MinRTT)
	}
}

// External CUBIC standing queue activates TCP-friendly AIMD and exits cleanly
// once the external queue clears; a solo shrinking bufferbloat queue never triggers it.
func TestCompetitiveModeFairnessAndSoloBufferbloat(t *testing.T) {
	// 1. Solo shrinking bufferbloat must NOT enter competitive mode.
	var solo Controller
	now := time.Unix(200, 0)
	v := Sample{Name: "udp4", Up: true, RTT: 80, MinRTT: 30, Jitter: 3}
	solo.rate, solo.service = 1e6, 1e6
	solo.smoothed = v
	for _, st := range []float64{55, 48, 40, 33, 25, 16} {
		now = now.Add(ReportInterval)
		solo.Sent(now, int(solo.rate*ReportInterval.Seconds()))
		solo.Feedback(now, v, Report{Delivery: 8e5, Queue: st, Standing: st}, 0)
		if solo.competition.active {
			t.Fatalf("solo shrinking bufferbloat falsely entered competitive mode at standing=%.1f", st)
		}
	}

	// 2. Persistent external CUBIC queue enters competitive mode, grows additively,
	// backs off by 0.78x on loss, and exits when standing delay clears.
	var comp Controller
	now = time.Unix(300, 0)
	comp.rate, comp.service = 1e6, 1e6
	comp.smoothed = v
	comp.smoothed.Delivery = 1e6
	for i := range 8 {
		now = now.Add(ReportInterval)
		comp.Sent(now, int(comp.rate*ReportInterval.Seconds()))
		// Oscillating CUBIC-like standing queue (not flat propagation step).
		st := 85.0 + float64((i%3)*6)
		comp.Feedback(now, Sample{Name: "udp4", Up: true, RTT: 30 + st, MinRTT: 30, Jitter: 4},
			Report{Delivery: min(comp.rate, 1e6), Queue: st + 6, Standing: st}, 0)
	}
	if !comp.competition.active {
		t.Fatal("failed to enter competitive mode against persistent standing queue")
	}
	beforeLoss := comp.rate
	now = now.Add(ReportInterval)
	comp.Sent(now, int(comp.rate*ReportInterval.Seconds()))
	comp.Feedback(now, Sample{Name: "udp4", Up: true, RTT: 120, MinRTT: 30, Jitter: 4},
		Report{Delivery: beforeLoss, Queue: 90, Standing: 88, Loss: .01}, 0)
	if comp.rate >= beforeLoss || comp.rate < beforeLoss*.70 {
		t.Fatalf("unexpected competitive loss response: before=%.0f after=%.0f", beforeLoss, comp.rate)
	}
	// Exit once standing delay clears (<18ms for 2 ticks).
	for range 2 {
		now = now.Add(ReportInterval)
		comp.Sent(now, int(comp.rate*ReportInterval.Seconds()))
		comp.Feedback(now, Sample{Name: "udp4", Up: true, RTT: 34, MinRTT: 30, Jitter: 3},
			Report{Delivery: comp.rate, Queue: 4, Standing: 4}, 0)
	}
	if comp.competition.active {
		t.Fatal("failed to exit competitive mode after standing queue cleared")
	}
}

// multi-tick draining at 50ms cadence must never
// recursively ratchet c.service down to our own lowered drain rate.
func TestVolatileCliffDrainNoDeathSpiral(t *testing.T) {
	var c Controller
	now := time.Unix(400, 0)
	v := Sample{Name: "udp4", Up: true, RTT: 30, MinRTT: 30, Jitter: 2}
	const fastPeriod = 50 * time.Millisecond
	// Learn 50 Mbps peak.
	c.rate = 6e6
	c.smoothed = v
	c.peak.rate, c.peak.at = 6e6, now
	// Cliff to 5 Mbps (625 KB/s) with 150ms queue across 4 consecutive 50ms ticks.
	const cliffCap = 625000.0
	for i := range 4 {
		now = now.Add(fastPeriod)
		c.Sent(now, int(c.rate*fastPeriod.Seconds()))
		q := 150.0 - float64(i)*15
		c.Feedback(now, Sample{Name: "udp4", Up: true, RTT: 30 + q, MinRTT: 30, Jitter: 3},
			Report{Delivery: cliffCap, Queue: q, Standing: q}, 0)
	}
	if c.service < cliffCap*.85 {
		t.Fatalf("drain ratcheted c.service below cliff capacity: got %.0f want >= %.0f", c.service, cliffCap*.85)
	}
}

// App-limited keepalive traffic (<60% of pacing rate, zero queue) must not
// overwrite recent loaded delivery history with tiny keepalive samples.
func TestAppLimitedKeepalivePreservesHistory(t *testing.T) {
	var c Controller
	now := time.Unix(500, 0)
	v := Sample{Name: "udp4", Up: true, RTT: 24, MinRTT: 24, Jitter: 2}
	c.rate = 6e6
	c.smoothed = v
	for range 3 {
		now = now.Add(ReportInterval)
		c.Sent(now, int(5e6*ReportInterval.Seconds()))
		c.Feedback(now, v, Report{Delivery: 5e6}, 0)
	}
	// 2.5s of 24 Kbps (3 KB/s) keepalives.
	for range 16 {
		now = now.Add(ReportInterval)
		c.Sent(now, 450)
		c.Feedback(now, v, Report{Delivery: 3000}, 0)
	}
	if max(c.recent[0], c.recent[1], c.recent[2]) < 4e6 {
		t.Fatalf("keepalives poisoned recent delivery history: %+v", c.recent)
	}
}

// Sparse interactive mice/VoIP datagrams jump ahead of bulk pacer queue
// while preserving total wire byte accounting on the path.
func TestSparseMiceFastLanePriority(t *testing.T) {
	var s Pacer
	now := time.Unix(600, 0)
	plan := Plan{Primary: "udp4", K: 1, Paths: []Sample{{Name: "udp4", Up: true, RTT: 20, Rate: 1e6}}}
	bulk := make([]byte, 1200)
	mice := make([]byte, 80)

	// Build ~12ms of bulk pacing queue.
	for i := range 10 {
		plan.Flow = 100
		if _, err := s.Schedule(plan, now, uint64(i+1), bulk); err != nil {
			t.Fatalf("bulk setup %d: %v", i, err)
		}
	}
	beforeNext := s.paths[0].next
	if beforeNext.Sub(now) < 10*time.Millisecond {
		t.Fatalf("expected >=10ms bulk backlog, got %v", beforeNext.Sub(now))
	}

	// Submit a sparse 80B mice packet: must be scheduled immediately (At == now)
	// AND still add its wire serialization time onto s.paths[0].next.
	plan.Flow = 1
	pkts, err := s.Schedule(plan, now, 11, mice)
	if err != nil {
		t.Fatalf("mice packet rejected during bulk backlog: %v", err)
	}
	if !pkts[0].At.Equal(now) {
		t.Fatalf("mice packet queued behind bulk: delay=%v", pkts[0].At.Sub(now))
	}
	if !s.paths[0].next.After(beforeNext) {
		t.Fatalf("mice packet bypassed wire rate accounting: before=%v after=%v", beforeNext, s.paths[0].next)
	}
}

// A flow pinned to a slower-RTT healthy UDP path must stay pinned
// rather than snapping back to a lower-RTT sibling path on every packet.
func TestMultipathSkewPinningNoStaticRTTSnapBack(t *testing.T) {
	var s Pacer
	now := time.Unix(700, 0)
	fast := Sample{Name: "udp4", Up: true, RTT: 24, MinRTT: 24, Jitter: 4, Rate: 5e6, ShardBytes: 1414}
	slow := Sample{Name: "udp6", Up: true, RTT: 124, MinRTT: 124, Jitter: 4, Rate: 5e6, ShardBytes: 1414}
	plan := Plan{Primary: "udp4", Secondary: "udp6", K: 1, Paths: []Sample{fast, slow}, Flow: 202}
	payload := make([]byte, 1200)

	// Explicitly bind flow 202 to slow path udp6.
	s.remember(&plan, now, "udp6")
	for seq := uint64(1); seq <= 50; seq++ {
		pkts, err := s.Schedule(plan, now, seq, payload)
		if err != nil || len(pkts) != 1 || pkts[0].Path != "udp6" {
			t.Fatalf("seq %d snapped off pinned slow UDP path: pkts=%+v err=%v", seq, pkts, err)
		}
		// Advance faster than packet tx time so bound.start > now on every packet!
		now = now.Add(200 * time.Microsecond)
	}
}
