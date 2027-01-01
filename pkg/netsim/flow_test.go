package netsim

import (
	"os"
	"testing"
)

// Fixed offered loads allow the delivery and latency distributions to be
// compared together. Recording only received bytes hides an overloaded queue.
func TestCapacitySweep(t *testing.T) {
	if os.Getenv("LOSUTE_FLOW") != "1" {
		t.Skip("set LOSUTE_FLOW=1 to replay the capacity sweep")
	}
	const seconds = 24
	seeds := []int64{13, 97, 329}
	for _, tc := range []struct {
		name                  string
		scenario              string
		load, perPath, uplink int
		multi                 bool
	}{
		{"unconstrained", "clean", 1200, 0, 0, false},
		{"narrow", "clean", 140, 192, 0, false},
		{"medium", "clean", 640, 1024, 0, false},
		{"parallel", "clean", 900, 768, 0, true},
		{"shared", "shared", 80, 0, 0, true},
		{"jitter", "mixed", 200, 512, 0, true},
		{"variable", "volatile", 65, 0, 0, true},
		{"chaos", "chaos", 60, 0, 0, true},
	} {
		var r Results
		for _, seed := range seeds {
			c := DefaultConfig()
			c.Scenario, c.Seed, c.Load = tc.scenario, seed, tc.load
			c.Bandwidth, c.UplinkKbps = tc.perPath, tc.uplink
			c.Multi, c.FEC, c.Relay = tc.multi, tc.multi, false
			lab, err := NewLab(c)
			if err != nil {
				t.Fatal(err)
			}
			for range seconds {
				lab.Step()
			}
			lab.Finish()
			r.Add(lab)
		}
		if r.Received == 0 || r.Received > r.Sent || r.Timely > r.Received {
			t.Fatal(tc.name, r.Received)
		}
		t.Logf("case=%s sent=%d received=%d timely=%d Kbps=%.1f p50=%d p95=%d p99=%d bytes=%d shared_drops=%d", tc.name, r.Sent, r.Received, r.Timely, float64(r.Received*PayloadBytes*8)/float64(seconds*len(seeds)*1000), r.Percentile(.5), r.Percentile(.95), r.Percentile(.99), r.WireBytes, r.SharedDrops)
	}
}
