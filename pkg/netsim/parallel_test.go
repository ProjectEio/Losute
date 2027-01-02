package netsim

import (
	"slices"
	"testing"

	"losute/pkg/route"
)

// Pair channel counts against identical offered traffic. A shared FIFO
// represents one uplink. Independent caps model per-connection shaping.
func TestParallelChannelMatrix(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		shared, outage, tcpOnly bool
		flows                   int
	}{
		{"shared", true, false, false, 16},
		{"socket-outage", true, true, false, 16},
		{"per-socket", false, false, false, 16},
		{"tcp-stall", true, true, true, 8},
		{"one-flow", true, false, false, 1},
	} {
		for _, parallel := range []bool{false, true} {
			name := tc.name + "-base"
			if parallel {
				name = tc.name + "-parallel"
			}
			t.Run(name, func(t *testing.T) {
				var links []FlowLink
				for _, suffix := range []string{"", route.ParallelSuffix} {
					if !parallel && suffix != "" {
						break
					}
					for _, n := range []string{"udp4", "tcp4"} {
						if tc.tcpOnly && n == "udp4" {
							continue
						}
						spec := FlowLink{Name: n + suffix, IsTCP: n == "tcp4", CapMbps: 8, BaseOWDMs: 12, MaxQueueMs: 60, JitterMs: 2}
						if tc.shared {
							spec.SharedGroup = 1
							spec.CapMbps = 32
						}
						links = append(links, spec)
					}
				}
				load := FlowTraffic{OfferMbps: 30, BulkBytes: 1200, BulkFlows: tc.flows}
				mid := slices.Clone(links)
				if tc.outage {
					mid[0].CapMbps = 0
				}
				phases := []FlowPhase{{2, links, load}, {4, mid, load}, {6, links, load}}
				for i := range *flowSeeds {
					seed := uint64(9000 + i)
					r := RunFlowSim(name, phases, true, true, seed)
					checkFlowReport(t, r, seed)
					if parallel && r.PhaseBytes[1] == 0 {
						t.Fatal("no traffic carried during the outage")
					}
					if tc.shared && r.GoodputMbps > links[0].CapMbps {
						t.Fatal("counted the same uplink twice")
					}
				}
			})
		}
	}
}
