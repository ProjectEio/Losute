package netsim

import (
	"bytes"
	"encoding/json"
	"flag"
	"math"
	"testing"
	"time"

	"losute/pkg/route"
)

type flowCase struct {
	name     string
	multi    bool
	minGoodM float64
	phases   []FlowPhase
}

// Test a sustained path change, several changes inside a feedback horizon,
// correlated queues that split again, and new flows joining mid-transfer.
func dynamicCases() []flowCase {
	load := FlowTraffic{OfferMbps: 40, BulkBytes: 1200, BulkFlows: 8, MiceHz: 60, MiceBytes: 80}
	radio := FlowLink{Name: "udp4", CapMbps: 50, MaxQueueMs: 160, BaseOWDMs: 12, JitterMs: 5}
	other := FlowLink{Name: "udp6", CapMbps: 50, MaxQueueMs: 160, BaseOWDMs: 16, JitterMs: 5}
	var fast, sharing, fade []FlowPhase
	for i := range 60 {
		link := radio
		link.CapMbps = []float64{60, 8, 3, 32, 60, 60}[i%6]
		fast = append(fast, FlowPhase{float64(i+1) / 10, []FlowLink{link}, load})
	}
	for i := range 8 {
		a, b := radio, other
		a.CapMbps, b.CapMbps = 25, 25
		if i%2 == 1 {
			a.SharedGroup, b.SharedGroup = 1, 1
		}
		sharing = append(sharing, FlowPhase{float64(i + 1), []FlowLink{a, b}, load})
		a, b = radio, other
		if i%2 == 0 {
			a.CapMbps, b.CapMbps = 5, 50
			a.RandomLoss = .12
		} else {
			a.CapMbps, b.CapMbps = 50, 5
			b.RandomLoss = .12
		}
		fade = append(fade, FlowPhase{float64(i + 1), []FlowLink{a, b}, load})
	}
	heavy := load
	heavy.OfferMbps, heavy.BulkFlows = 85, 64
	changed := radio
	changed.BaseOWDMs = 42
	thin := load
	thin.OfferMbps = 0
	noisy := radio
	noisy.RandomLoss, noisy.JitterMs = .25, 18
	return []flowCase{
		{"Sub-RTT-Capacity", false, 1, fast},
		{"Couple-Decouple", true, 5, sharing},
		{"Anti-phase-Fade", true, 5, fade},
		{"64-Streams", true, 25, []FlowPhase{{6, []FlowLink{radio, other}, heavy}}},
		{"Propagation-Step", false, 2, []FlowPhase{{3, []FlowLink{radio}, load}, {8, []FlowLink{changed}, load}, {11, []FlowLink{radio}, load}}},
		{"Quiet-Then-Burst", false, 2, []FlowPhase{{3, []FlowLink{radio}, load}, {5, []FlowLink{radio}, thin}, {8, []FlowLink{radio}, load}}},
		{"Wireless-25pct", false, .2, []FlowPhase{{8, []FlowLink{noisy}, load}}},
	}
}

var flowSeeds = flag.Int("flow-seeds", 1, "independent deterministic runs per packet scenario")

func flowCases() []flowCase {
	cases := []flowCase{
		// 1. Clean high-bandwidth & bufferbloat baseline
		{"BW-100M-Clean", false, 50, []FlowPhase{{6, []FlowLink{{Name: "udp4", CapMbps: 100, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 2}}, FlowTraffic{OfferMbps: 95, BulkFlows: 4, BulkBytes: 1400}}}},
		{"Bufferbloat-1000ms", false, 5, []FlowPhase{{6, []FlowLink{{Name: "udp4", CapMbps: 10, MaxQueueMs: 1000, BaseOWDMs: 20, JitterMs: 5}}, FlowTraffic{OfferMbps: 20, BulkFlows: 2, BulkBytes: 1200}}}},
		{"Cliff-50M-3M-50M", false, 10, []FlowPhase{
			{2.5, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3}}, FlowTraffic{OfferMbps: 45, BulkFlows: 2, BulkBytes: 1200}},
			{5.0, []FlowLink{{Name: "udp4", CapMbps: 3, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3}}, FlowTraffic{OfferMbps: 45, BulkFlows: 2, BulkBytes: 1200}},
			{8.0, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3}}, FlowTraffic{OfferMbps: 45, BulkFlows: 2, BulkBytes: 1200}},
		}},
		{"Cell-GilbertBurst", false, 1.0, []FlowPhase{{6, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 120, BaseOWDMs: 15, JitterMs: 10, BurstEnter: 0.02, BurstStay: 0.72}}, FlowTraffic{OfferMbps: 35, BulkFlows: 2, BulkBytes: 1200}}}},
		{"Cell-HighLoss20%", false, 0.2, []FlowPhase{{6, []FlowLink{{Name: "udp4", CapMbps: 30, MaxQueueMs: 150, BaseOWDMs: 25, JitterMs: 18, RandomLoss: 0.20}}, FlowTraffic{OfferMbps: 20, BulkFlows: 2, BulkBytes: 1200}}}},
		{"Mixed-60HzGame+Bulk", false, 10, []FlowPhase{{6, []FlowLink{{Name: "udp4", CapMbps: 20, MaxQueueMs: 100, BaseOWDMs: 15, JitterMs: 4}}, FlowTraffic{OfferMbps: 35, BulkFlows: 2, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}}}},
		{"TCP-Only-Loss3%", false, 2, []FlowPhase{{6, []FlowLink{{Name: "tcp4", CapMbps: 30, MaxQueueMs: 150, BaseOWDMs: 18, JitterMs: 6, RandomLoss: 0.03, IsTCP: true}}, FlowTraffic{OfferMbps: 25, BulkFlows: 2, BulkBytes: 1200}}}},

		// 2. Deep Multipath Matrix
		{"MP-Sym-4Flow(2x40M)", true, 40, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 6},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 6},
		}, FlowTraffic{OfferMbps: 70, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-Skew50ms-4Flow", true, 25, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 6, RandomLoss: 0.01},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 62, JitterMs: 8, RandomLoss: 0.01},
		}, FlowTraffic{OfferMbps: 65, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-Skew50ms-1Flow", true, 25, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 6},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 62, JitterMs: 8},
		}, FlowTraffic{OfferMbps: 55, BulkFlows: 1, BulkBytes: 1200}}}},
		{"MP-FastRTTSlowBW", true, 35, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 5, MaxQueueMs: 100, BaseOWDMs: 10, JitterMs: 3},
			{Name: "udp6", CapMbps: 80, MaxQueueMs: 100, BaseOWDMs: 16, JitterMs: 4},
		}, FlowTraffic{OfferMbps: 70, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-SharedBottleneck", true, 20, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 8, SharedGroup: 1},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 16, JitterMs: 8, SharedGroup: 1},
		}, FlowTraffic{OfferMbps: 55, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-UDP4+TCP4-Mixed", true, 3, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 35, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 10, RandomLoss: 0.03},
			{Name: "tcp4", CapMbps: 25, MaxQueueMs: 150, BaseOWDMs: 18, JitterMs: 12, RandomLoss: 0.02, IsTCP: true},
		}, FlowTraffic{OfferMbps: 45, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-LossyPri+CleanSec", true, 10, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 12, RandomLoss: 0.14},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 28, JitterMs: 8, RandomLoss: 0.005},
		}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200}}}},
		{"MP-MiceGame+Bulk", true, 10, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 5, RandomLoss: 0.02},
			{Name: "udp6", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 38, JitterMs: 8, RandomLoss: 0.01},
		}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}}}},
		{"MP-PrimaryBlackout", true, 15, []FlowPhase{
			{2, []FlowLink{{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 4}, {Name: "udp6", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 24, JitterMs: 6}}, FlowTraffic{OfferMbps: 25, BulkFlows: 4, BulkBytes: 1200}},
			{4, []FlowLink{{Name: "udp4", CapMbps: 0, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 4}, {Name: "udp6", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 24, JitterMs: 6}}, FlowTraffic{OfferMbps: 25, BulkFlows: 4, BulkBytes: 1200}},
			{6, []FlowLink{{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 4}, {Name: "udp6", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 24, JitterMs: 6}}, FlowTraffic{OfferMbps: 25, BulkFlows: 4, BulkBytes: 1200}},
		}},
		{"MP-3Path-TotalChaos", true, 3, []FlowPhase{
			{2, []FlowLink{
				{Name: "udp4", CapMbps: 50, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 12, RandomLoss: 0.02, SpikeProb: 0.03, SpikeMs: 60},
				{Name: "udp6", CapMbps: 25, MaxQueueMs: 120, BaseOWDMs: 32, JitterMs: 18, BurstEnter: 0.02, BurstStay: 0.65},
				{Name: "tcp4", CapMbps: 15, MaxQueueMs: 200, BaseOWDMs: 22, JitterMs: 15, RandomLoss: 0.02, IsTCP: true},
			}, FlowTraffic{OfferMbps: 40, BulkFlows: 8, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{4, []FlowLink{
				{Name: "udp4", CapMbps: 4, MaxQueueMs: 80, BaseOWDMs: 45, JitterMs: 35, BurstEnter: 0.04, BurstStay: 0.75, SpikeProb: 0.08, SpikeMs: 120},
				{Name: "udp6", CapMbps: 45, MaxQueueMs: 120, BaseOWDMs: 18, JitterMs: 10, RandomLoss: 0.05},
				{Name: "tcp4", CapMbps: 10, MaxQueueMs: 200, BaseOWDMs: 55, JitterMs: 25, RandomLoss: 0.05, IsTCP: true},
			}, FlowTraffic{OfferMbps: 40, BulkFlows: 16, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{6, []FlowLink{
				{Name: "udp4", CapMbps: 0, MaxQueueMs: 80, BaseOWDMs: 45, JitterMs: 35},
				{Name: "udp6", CapMbps: 18, MaxQueueMs: 120, BaseOWDMs: 28, JitterMs: 22, RandomLoss: 0.14, BurstEnter: 0.03, BurstStay: 0.70},
				{Name: "tcp4", CapMbps: 25, MaxQueueMs: 200, BaseOWDMs: 20, JitterMs: 10, RandomLoss: 0.01, IsTCP: true},
			}, FlowTraffic{OfferMbps: 35, BulkFlows: 8, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
		}},
	}

	return append(cases, dynamicCases()...)
}

func TestMultipathFlowControlMatrix(t *testing.T) {
	for i, tc := range flowCases() {
		t.Run(tc.name, func(t *testing.T) {
			for trial := range *flowSeeds {
				seed := uint64(800 + i + trial*1024)
				r := RunFlowSim(tc.name, tc.phases, tc.multi, true, seed)
				checkFlowReport(t, r, seed)
				if r.GoodputMbps < tc.minGoodM {
					t.Errorf("%s goodput %.2f Mbps below floor %.2f Mbps", tc.name, r.GoodputMbps, tc.minGoodM)
				}
			}
		})
	}
}

// Independent invariants supplement the throughput and delay matrix.
func TestFlowControlPathologyProbes(t *testing.T) {
	t.Run("EarlyBurstAt100Mbps", func(t *testing.T) {
		var rx route.Receiver
		now := time.Unix(100, 0)
		const pktBytes = 1400
		const total = 1339 // ~100 Mbps over 150ms
		dt := 150 * time.Millisecond / total
		for seq := uint64(1); seq <= total; seq++ {
			now = now.Add(dt)
			if seq >= 260 && seq < 280 { // 20-packet burst in first 20% of window
				continue
			}
			rx.Observe(seq, now.UnixMicro()-10000, pktBytes, now)
		}
		rep := rx.Snapshot(now)
		if rep.Burst != 20 || math.Abs(rep.Loss-20.0/(total-3)) > 1e-9 {
			t.Fatalf("lost prefix in a single report: %+v", rep)
		}
		t.Logf("100Mbps 20-pkt early burst (trueLoss=1.49%%): reportedLoss=%.2f%% reportedBurst=%d", rep.Loss*100, rep.Burst)
	})

	t.Run("StandingQueueAcross30s", func(t *testing.T) {
		var rx route.Receiver
		var ctrl route.Controller
		now := time.Unix(100, 0)
		const capBps = 20e6 / 8
		rx.Observe(1, now.UnixMicro()-12000, 1200, now)
		v0 := route.Sample{Name: "udp4", Up: true, RTT: 24, MinRTT: 24, Jitter: 2}
		for range 12 {
			ctrl.Update(v0, route.Report{Delivery: capBps}, 0)
		}
		rate := capBps
		var seq uint64 = 1
		var preRate, postRate float64
		for step := 1; step <= 220; step++ {
			nPkts := max(1, int(rate*route.ReportInterval.Seconds()/1200))
			for k := range nPkts {
				at := now.Add(time.Duration(float64(route.ReportInterval) * float64(k) / float64(nPkts)))
				seq++
				rx.Observe(seq, at.UnixMicro()-int64((12+45)*1000), 1200, at)
			}
			now = now.Add(route.ReportInterval)
			rep := rx.Snapshot(now)
			rate = ctrl.Update(route.Sample{Name: "udp4", Up: true, RTT: 69, MinRTT: 24, Jitter: 2}, rep, 0).Rate
			if step == 198 {
				preRate = rate * 8 / 1e6
			}
			if step == 215 {
				postRate = rate * 8 / 1e6
				if rep.Standing < 40 || rep.Queue < float64(route.MaxQueue/time.Millisecond) || postRate > preRate*1.1 {
					t.Fatalf("queue rebased while busy: %+v, before %.2f after %.2f", rep, preRate, postRate)
				}
			}
		}
		t.Logf("standing 45ms queue: rate@29.7s=%.2f Mbps -> rate@32.2s=%.2f Mbps", preRate, postRate)
	})

	t.Run("HighWirelessLossDeadlock", func(t *testing.T) {
		for _, loss := range []float64{0.10, 0.15, 0.20, 0.25} {
			var ctrl route.Controller
			rate := route.InitialRate
			const capBps = 50e6 / 8
			for range 80 {
				sent := min(rate, capBps)
				rate = ctrl.Update(
					route.Sample{Name: "udp4", Up: true, RTT: 25, MinRTT: 25, Jitter: 10, Loss: loss},
					route.Report{Delivery: sent * (1 - loss), Queue: 0, Jitter: 10, Loss: loss},
					0,
				).Rate
			}
			if rate < .8*capBps || rate > capBps*(1+float64(route.MaxQueue)/float64(route.ReportInterval))+1 {
				t.Fatalf("loss %.2f, rate %.2f Mbps out of range", loss, rate*8e-6)
			}
			t.Logf("50Mbps 0ms-queue randomLoss=%.0f%% -> 12s rate=%.2f Mbps", loss*100, rate*8/1e6)
		}
	})

	t.Run("UplinkGuardMultiPeerCoupling", func(t *testing.T) {
		var guard route.UplinkGuard
		now := time.Unix(100, 0)
		var p route.Pressure
		for i := range 64 {
			q := 0.0
			if i < 2 {
				q = 14
			}
			p.Add(now, route.Sample{Name: "udp4", Up: true, Delivery: 500000, RTT: 20 + q, MinRTT: 20, Jitter: 4, Queue: q})
		}
		guard.Observe(p)
		if guard.Active(now) || guard.Cautious(now) {
			t.Fatal("two peers suppressed independent writers")
		}
		t.Logf("64-peer room with 2 congested remotes -> global UplinkGuard.Active=%v", guard.Active(now))
	})

	t.Run("MultiShardFECPathSkew", func(t *testing.T) {
		var dec route.Decoder
		var pacer route.Pacer
		plan := route.Plan{Primary: "udp4", K: 2, M: 1, Paths: []route.Sample{{Name: "udp4", Up: true, Rate: 1e9, Jitter: 12, ShardBytes: 1414}}}
		payload := bytes.Repeat([]byte{0x5c}, 1200)
		first, err := pacer.Schedule(plan, time.Unix(1, 0), 1, payload)
		if err != nil || len(first) < 3 {
			t.Fatalf("failed to encode K=2,M=1 block: len=%d err=%v", len(first), err)
		}
		dec.Push(first[0].Frame)
		now := time.Unix(1, 0)
		for s := uint64(2); s <= 366; s++ { // ~35ms skew at 100 Mbps
			now = now.Add(96 * time.Microsecond)
			pkts, err := pacer.Schedule(plan, now, s, payload)
			if err != nil {
				t.Fatal(err)
			}
			dec.Push(pkts[0].Frame)
			dec.Push(pkts[1].Frame)
		}
		out, rec := dec.Push(first[2].Frame)
		if !bytes.Equal(out, payload) || rec != 1 {
			t.Fatalf("failed repair after 365 groups, recovered=%d", rec)
		}
		if duplicate, _ := dec.Push(first[1].Frame); duplicate != nil {
			t.Fatal("delivered twice")
		}
	})
}

func checkFlowReport(t *testing.T, r FlowReport, seed uint64) {
	t.Helper()
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("seed=%d %s", seed, data)
	if r.Sent == 0 || r.Delivered > r.Sent || r.GoodputMbps > r.WireMbps || r.PacerDropPct > r.E2ELossPct || r.JainFair > 1+1e-12 || r.P50Ms > r.P95Ms || r.P95Ms > r.P99Ms {
		t.Fatalf("invalid byte or packet accounting %+v", r)
	}
}
