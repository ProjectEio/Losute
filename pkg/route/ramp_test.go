package route

import (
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
