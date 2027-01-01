package route

import "testing"

// A report can straddle a burst. A small delivery deficit together with
// ordinary wireless variation is not evidence of a growing queue.
func TestNoisyPathPartialWindows(t *testing.T) {
	for _, load := range []float64{.81, .9, .99} {
		var c Controller
		v := Sample{Name: "udp4", Up: true, MinRTT: 25, Jitter: 15}
		rate := InitialRate
		for i := range 12 {
			delay := float64(1 + i%3)
			v.RTT = v.MinRTT + delay
			next := c.Update(v, Report{Queue: delay, Delivery: load * rate}, 0)
			if next.Rate <= rate || c.limited != 0 {
				t.Fatalf("load %.2f report %d: rate %.0f -> %.0f, cooldown %d", load, i, rate, next.Rate, c.limited)
			}
			rate = next.Rate
		}
	}
}

func TestNoisyPathSpikeAndBacklog(t *testing.T) {
	for _, jitter := range []float64{20, 30} {
		var c Controller
		v := Sample{Name: "udp4", Up: true, MinRTT: 25, Jitter: jitter}
		step := func(delay float64) Sample {
			v.RTT = v.MinRTT + delay
			return c.Update(v, Report{Queue: delay, Delivery: .92 * max(c.rate, InitialRate)}, 0)
		}
		step(2)
		before := step(2)
		spike := jitter * 1.2
		if got := step(spike); got.Rate != before.Rate || c.limited != 0 || got.Queue > 0 {
			t.Fatalf("isolated spike caused congestion response: %+v, cooldown %d", got, c.limited)
		}
		resumed := step(2)
		if resumed.Rate <= before.Rate || c.limited != 0 {
			t.Fatal("no recovery after one spike")
		}
		step(spike)
		c.MissingFeedback()
		if got := step(spike); got.Rate != resumed.Rate || c.limited != 0 {
			t.Fatal("a missing report joined two isolated spikes")
		}
		if got := step(spike); got.Rate >= resumed.Rate || c.limited == 0 {
			t.Fatalf("sustained delay ignored: %+v", got)
		}
	}
}
