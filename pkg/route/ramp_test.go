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
