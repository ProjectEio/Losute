package netsim

import (
	"slices"
	"strings"
	"testing"
	"time"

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
		for _, mode := range []struct {
			label string
			width int
			setup time.Duration
		}{
			{"base", 1, 0}, {"parallel", 2, 0}, {"four", 4, 0}, {"auto", route.MaxChannels, 2 * route.ReportInterval},
		} {
			name := tc.name + "-" + mode.label
			t.Run(name, func(t *testing.T) {
				var links []FlowLink
				for index := 1; index <= mode.width; index++ {
					for _, n := range []string{"udp4", "tcp4"} {
						if tc.tcpOnly && n == "udp4" {
							continue
						}
						spec := FlowLink{ChannelSetup: mode.setup, Name: route.ChannelName(n, index), IsTCP: n == "tcp4", CapMbps: 8, BaseOWDMs: 12, MaxQueueMs: 60, JitterMs: 2}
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
					if mode.setup > 0 && tc.flows == 1 && strings.Contains(r.PathShares, "#3") {
						t.Fatal("scaled a single active flow")
					}
					if mode.width > 1 && r.PhaseBytes[1] == 0 {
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
