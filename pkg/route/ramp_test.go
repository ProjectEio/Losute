package route

import (
	"math/rand/v2"
	"testing"
	"time"
)

func TestNoisyPathRamp(t *testing.T) {
	next := func(jitter float64, report Report) float64 {
		t.Helper()
		var c Controller
		v := Sample{Name: "udp4", Up: true, RTT: 25, MinRTT: 25, Jitter: jitter}
		first := c.Update(v, Report{Delivery: InitialRate}, 0).Rate
		if first >= InitialRate*1.1 {
			t.Fatal("single burst authorized a fast ramp")
		}
		report.Delivery = first
		return c.Update(v, report, 0).Rate/first - 1
	}
	normal := next(10, Report{Reordered: 1})
	gain := next(10, Report{})
	if gain <= normal || gain > float64(MaxQueue)/float64(ReportInterval)+1e-9 ||
		next(30, Report{}) >= gain {
		t.Fatal("growth did not track the response and queue budgets")
	}
	for _, f := range []Report{{Loss: .01}, {Queue: 14}, {Reordered: 2}} {
		if next(10, f) > normal {
			t.Fatal("accelerated under pressure", f)
		}
	}
}

// A simple saturated sender with one report of feedback delay. Check that
// the new ramp does not keep growing through capacity on a noisy path.
func TestNoisyPathBottleneck(t *testing.T) {
	for _, jitter := range []float64{10, 20, 30} {
		for _, mbps := range []float64{.8, 4, 50} {
			var c Controller
			capacity := mbps * 1e6 / 8
			rate, backlog, peak := InitialRate, 0.0, 0.0
			var reached time.Duration
			for at := ReportInterval; at <= 12*time.Second; at += ReportInterval {
				backlog += rate * ReportInterval.Seconds()
				sent := min(backlog, capacity*ReportInterval.Seconds())
				backlog -= sent
				queue := 1000 * backlog / capacity
				peak = max(peak, queue)
				v := Sample{Up: true, Name: "udp4", MinRTT: 25, RTT: 25 + queue, Jitter: jitter}
				f := Report{Delivery: sent / ReportInterval.Seconds(), Queue: queue, Jitter: jitter}
				rate = c.Update(v, f, 0).Rate
				if reached == 0 && f.Delivery >= .8*capacity {
					reached = at
				}
			}
			t.Logf("jitter=%.0fms capacity=%.1fMbps reached 80%% in %v, peak queue=%.1fms", jitter, mbps, reached, peak)
			if reached == 0 || reached > 5*time.Second || peak > 2*float64(MaxQueue.Milliseconds()) {
				t.Fatal("slow startup or sustained overshoot")
			}
		}
	}
}

// Simulate realistic cellular wireless variation where RTT and one-way transit
// fluctuate slightly above their floor even with zero bottleneck backlog, and
// per-window delivery can sit slightly below the pacing ceiling.
func TestNoisyPathWirelessJitter(t *testing.T) {
	for _, tc := range []struct {
		name     string
		jitter   float64
		noiseMS  float64
		eff      float64
		capMbps  float64
		wantMbps float64
	}{
		{"mild-5ms-exact", 15, 5, 1.00, 50, 35},
		{"mild-5ms-95pct", 15, 5, .95, 50, 35},
		{"mild-3ms-90pct", 10, 3, .90, 25, 20},
		{"cellular-12ms-95pct", 15, 12, .95, 50, 30},
		{"cellular-20ms-92pct", 20, 20, .92, 50, 25},
		{"cellular-bottleneck-4Mbps", 15, 12, .95, 4, 3.0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Controller
			rng := rand.New(rand.NewPCG(42, 99))
			capBps := tc.capMbps * 1e6 / 8
			rate, backlog, peakQ := InitialRate, 0.0, 0.0
			var delivered float64
			var measured time.Duration
			for at := ReportInterval; at <= 10*time.Second; at += ReportInterval {
				backlog += rate * tc.eff * ReportInterval.Seconds()
				sent := min(backlog, capBps*ReportInterval.Seconds())
				backlog -= sent
				if at > 8*time.Second {
					delivered += sent
					measured += ReportInterval
				}
				realQ := 1000 * backlog / capBps
				peakQ = max(peakQ, realQ)
				rttNoise := rng.Float64() * tc.noiseMS
				qNoise := rng.Float64() * tc.noiseMS * .6
				v := Sample{Up: true, Name: "udp4", MinRTT: 18, RTT: 18 + realQ + rttNoise, Jitter: tc.jitter}
				f := Report{Delivery: sent / ReportInterval.Seconds(), Queue: realQ + qNoise, Jitter: tc.jitter}
				rate = c.Update(v, f, 0).Rate
			}
			gotMbps := delivered * 8 / measured.Seconds() / 1e6
			t.Logf("delivered=%.2f Mbps pacing=%.2f Mbps peakRealQ=%.1fms", gotMbps, rate*8/1e6, peakQ)
			if gotMbps < tc.wantMbps || rate*8/1e6 < tc.wantMbps || peakQ > 2*float64(MaxQueue.Milliseconds()) {
				t.Fatalf("delivered=%.2f Mbps, want >= %.1f, peakRealQ=%.1fms", gotMbps, tc.wantMbps, peakQ)
			}
		})
	}
}

func TestHistoricalLossExpires(t *testing.T) {
	for _, source := range []string{"data", "heartbeat"} {
		t.Run(source, func(t *testing.T) {
			var c Controller
			v := Sample{Name: "udp4", Up: true, RTT: 25, MinRTT: 25, Jitter: 10}
			r := Report{Delivery: InitialRate}
			step := func() Sample {
				got := c.Update(v, r, 0)
				r.Delivery = got.Rate
				return got
			}
			first := step()
			if source == "data" {
				r.Loss = 1.0 / 61
			} else {
				v.Loss = 1.0 / 40
			}
			loss := step()
			if loss.Loss == 0 || loss.Rate > 1.1*first.Rate {
				t.Fatal("accelerated during loss", loss)
			}
			r.Loss, v.Loss = 0, 0
			recovered := step()
			if recovered.Loss == 0 || recovered.Rate > 1.1*loss.Rate {
				t.Fatal("forgot recent loss immediately")
			}
			for range 20 {
				if recovered.Loss == 0 {
					break
				}
				recovered = step()
			}
			if recovered.Loss != 0 {
				t.Fatalf("loss never expired: %g", recovered.Loss)
			}
			if next := step(); next.Rate <= 1.1*recovered.Rate {
				t.Fatal("noisy-path growth did not resume")
			}
			r.Loss = .001
			prior := r.Delivery
			if actual := step(); actual.Loss != r.Loss || actual.Rate > prior*1.1 {
				t.Fatal("ignored a fresh small loss", actual)
			}
		})
	}
}

func TestHistoricalLossStopsRedundantShards(t *testing.T) {
	var c Controller
	a := Sample{Up: true, Name: "udp4", MinRTT: 20, RTT: 20}
	b := Sample{Up: true, Name: "udp6", MinRTT: 55, RTT: 55}
	c.Update(a, Report{Delivery: InitialRate, Loss: 1.0 / 61}, 0)
	var current Sample
	for range 20 {
		current = c.Update(a, Report{Delivery: InitialRate / 2}, 0)
	}
	var picker Selector
	plan := picker.Choose([]Sample{current, b}, true, true)
	if plan.M != 0 || plan.Duplicate {
		t.Fatalf("historical loss %g still adds redundancy", current.Loss)
	}
}

func TestFlowletAffinityAndOverflow(t *testing.T) {
	now := time.Unix(100, 0)
	primary := Sample{Name: "udp4", Up: true, RTT: 25, MinRTT: 20, Jitter: 10, Rate: 4e6, ShardBytes: 1414}
	secondary := Sample{Name: "udp6", Up: true, RTT: 28, MinRTT: 22, Jitter: 10, Rate: 4e6, ShardBytes: 1414}
	tcpSec := Sample{Name: "tcp4", Up: true, RTT: 30, MinRTT: 25, Jitter: 10, Rate: 2e6, ShardBytes: MaxPayload}
	payload := make([]byte, 1200)

	// 1. A single flow under primary capacity stays strictly on primary (0 OOO).
	var pacer Pacer
	p := Plan{Primary: "udp4", Secondary: "udp6", K: 1, Paths: []Sample{primary, secondary}, Flow: 0x1234}
	for seq := uint64(1); seq <= 40; seq++ {
		pkts, err := pacer.Schedule(p, now, seq, payload)
		if err != nil || len(pkts) != 1 || pkts[0].Path != "udp4" {
			t.Fatalf("seq %d flipped path unexpectedly: %+v err=%v", seq, pkts, err)
		}
		now = now.Add(time.Millisecond)
	}

	// 2. When primary is heavily queued (> sticky margin), overflow cleanly uses fast UDP secondary.
	pacer.paths[0] = reservation{name: "udp4", next: now.Add(22 * time.Millisecond)}
	pkts, err := pacer.Schedule(p, now, 41, payload)
	if err != nil || len(pkts) != 1 || pkts[0].Path != "udp6" {
		t.Fatalf("saturated primary did not overflow to fast secondary: %+v err=%v", pkts, err)
	}

	// 3. A new flow with a TCP secondary starts on idle primary and stays there.
	var pacer2 Pacer
	pTCP := Plan{Primary: "udp4", Secondary: "tcp4", K: 1, Paths: []Sample{primary, tcpSec}, Flow: 0x5678}
	for seq := uint64(1); seq <= 20; seq++ {
		pkts, err := pacer2.Schedule(pTCP, now, seq, payload)
		if err != nil || len(pkts) != 1 || pkts[0].Path != "udp4" {
			t.Fatalf("seq %d spilled onto TCP secondary: %+v err=%v", seq, pkts, err)
		}
		now = now.Add(time.Millisecond)
	}
}
