package netsim

import (
	"testing"
	"time"
)

// TestDailyComplexityAndChaosMatrix exercises realistic daily application mixes,
// high-volatility mobile/Wi-Fi channels, zero-queue carrier token-bucket policers,
// external TCP CUBIC / UDP cross-traffic competition, 4-path heterogeneous meshes,
// dynamic role-swap & Wi-Fi->5G walkout handovers, and bandwidth/latency Pareto sweeps.
func TestDailyComplexityAndChaosMatrix(t *testing.T) {
	cases := []struct {
		name   string
		multi  bool
		phases []FlowPhase
		cross  *FlowCrossTraffic
	}{
		{"CloudGame-60fps+IFrame", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 35, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 5, RandomLoss: 0.01},
		}, FlowTraffic{VideoFPS: 60, VideoPFrameKB: 30, VideoIFrameKB: 120, VideoIFrameSec: 1.0, MiceHz: 125, MiceBytes: 64}}}, nil},

		{"TriplePlay-Game+VoIP+DL", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 25, MaxQueueMs: 120, BaseOWDMs: 14, JitterMs: 6, RandomLoss: 0.015},
		}, FlowTraffic{OfferMbps: 40, BulkFlows: 8, BulkBytes: 1200, MiceHz: 60, MiceBytes: 90, VoIPHz: 50, VoIPBytes: 160}}}, nil},

		{"ON-OFF-AppLimited-Web", false, []FlowPhase{{12, []FlowLink{
			{Name: "udp4", CapMbps: 60, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 4},
		}, FlowTraffic{OfferMbps: 55, BulkFlows: 4, BulkBytes: 1200, OnSec: 1.5, OffSec: 2.5, OffKeepaliveKbps: 24}}}, nil},

		{"P2P-Swarm-256Flows", true, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 50, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 5},
			{Name: "udp6", CapMbps: 50, MaxQueueMs: 100, BaseOWDMs: 28, JitterMs: 7},
		}, FlowTraffic{OfferMbps: 90, BulkFlows: 256, BulkBytes: 1200}}}, nil},

		{"SmallMTU-576B-PPPoE", false, []FlowPhase{{6, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 15, JitterMs: 4, MTU: 576},
		}, FlowTraffic{OfferMbps: 38, BulkFlows: 4, BulkBytes: 512}}}, nil},

		{"RevFeedback-Delay120+L25%", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 120, BaseOWDMs: 16, JitterMs: 6, FeedbackDelayMs: 120, FeedbackLoss: 0.25},
		}, FlowTraffic{OfferMbps: 38, BulkFlows: 4, BulkBytes: 1200}}}, nil},

		{"CarrierPolicer-ZeroQ-15M", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 100, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 3, PolicerMbps: 15, PolicerBurstKB: 120},
		}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200}}}, nil},

		{"HighSpeedRail-300kmh", false, []FlowPhase{{10, []FlowLink{
			{Name: "udp4", CapMbps: 25, MaxQueueMs: 140, BaseOWDMs: 22, JitterMs: 18, RandomLoss: 0.06, BurstEnter: 0.02, BurstStay: 0.65,
				WaveAmpMbps: 18, WavePeriodSec: 3.5, OWDWaveAmpMs: 15, HandoverEveryS: 2.2, HandoverDurMs: 260},
		}, FlowTraffic{OfferMbps: 30, BulkFlows: 4, BulkBytes: 1200, MiceHz: 50, MiceBytes: 100}}}, nil},

		{"WiFi24G-Microwave50Hz", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 35, MaxQueueMs: 100, BaseOWDMs: 8, JitterMs: 12, MicrowaveBurst: true},
		}, FlowTraffic{OfferMbps: 25, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}}}, nil},

		{"Elevator-Fade-Blackout", false, []FlowPhase{
			{2.5, []FlowLink{{Name: "udp4", CapMbps: 70, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 6}}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200, MiceHz: 50, MiceBytes: 100}},
			{4.5, []FlowLink{{Name: "udp4", CapMbps: 3, MaxQueueMs: 120, BaseOWDMs: 45, JitterMs: 30, RandomLoss: 0.22}}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200, MiceHz: 50, MiceBytes: 100}},
			{7.0, []FlowLink{{Name: "udp4", CapMbps: 0, MaxQueueMs: 120, BaseOWDMs: 45, JitterMs: 30}}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200, MiceHz: 50, MiceBytes: 100}},
			{11.0, []FlowLink{{Name: "udp4", CapMbps: 65, MaxQueueMs: 100, BaseOWDMs: 15, JitterMs: 6}}, FlowTraffic{OfferMbps: 50, BulkFlows: 4, BulkBytes: 1200, MiceHz: 50, MiceBytes: 100}},
		}, nil},

		{"FastSineChaos-5M<->75M", false, []FlowPhase{{10, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 120, BaseOWDMs: 18, JitterMs: 8, WaveAmpMbps: 35, WavePeriodSec: 2.0, OWDWaveAmpMs: 12},
		}, FlowTraffic{OfferMbps: 60, BulkFlows: 4, BulkBytes: 1200}}}, nil},

		{"vs-1xTCP-CUBIC-50M", false, []FlowPhase{{10, []FlowLink{
			{Name: "udp4", CapMbps: 50, MaxQueueMs: 100, BaseOWDMs: 15, JitterMs: 3},
		}, FlowTraffic{OfferMbps: 48, BulkFlows: 4, BulkBytes: 1200}}}, &FlowCrossTraffic{LinkIndex: 0, CubicFlows: 1}},

		{"vs-4xTCP-CUBIC-50M", false, []FlowPhase{{10, []FlowLink{
			{Name: "udp4", CapMbps: 50, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3},
		}, FlowTraffic{OfferMbps: 48, BulkFlows: 4, BulkBytes: 1200}}}, &FlowCrossTraffic{LinkIndex: 0, CubicFlows: 4}},

		{"vs-BurstyUDP-Cross-40M", false, []FlowPhase{{10, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 120, BaseOWDMs: 15, JitterMs: 4},
		}, FlowTraffic{OfferMbps: 38, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}}}, &FlowCrossTraffic{LinkIndex: 0, UDPBurstM: 25}},

		{"4Path-UltraHetero-Mesh", true, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 80, MaxQueueMs: 100, BaseOWDMs: 10, JitterMs: 3},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 120, BaseOWDMs: 26, JitterMs: 12, RandomLoss: 0.03},
			{Name: "wifi", CapMbps: 25, MaxQueueMs: 100, BaseOWDMs: 16, JitterMs: 14, SpikeProb: 0.03, SpikeMs: 50},
			{Name: "tcp4", CapMbps: 15, MaxQueueMs: 200, BaseOWDMs: 45, JitterMs: 12, RandomLoss: 0.01, IsTCP: true},
		}, FlowTraffic{OfferMbps: 135, BulkFlows: 16, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}}}, nil},

		{"DynamicRoleSwap-60M<->6M", true, []FlowPhase{
			{3.5, []FlowLink{{Name: "udp4", CapMbps: 60, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 4}, {Name: "udp6", CapMbps: 6, MaxQueueMs: 100, BaseOWDMs: 42, JitterMs: 8}}, FlowTraffic{OfferMbps: 55, BulkFlows: 8, BulkBytes: 1200}},
			{7.0, []FlowLink{{Name: "udp4", CapMbps: 6, MaxQueueMs: 100, BaseOWDMs: 48, JitterMs: 12}, {Name: "udp6", CapMbps: 60, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 4}}, FlowTraffic{OfferMbps: 55, BulkFlows: 8, BulkBytes: 1200}},
			{10.0, []FlowLink{{Name: "udp4", CapMbps: 35, MaxQueueMs: 100, BaseOWDMs: 16, JitterMs: 5}, {Name: "udp6", CapMbps: 35, MaxQueueMs: 100, BaseOWDMs: 18, JitterMs: 5}}, FlowTraffic{OfferMbps: 55, BulkFlows: 8, BulkBytes: 1200}},
		}, nil},

		{"WiFi->5G-WalkoutHandover", true, []FlowPhase{
			{2.5, []FlowLink{{Name: "wifi", CapMbps: 80, MaxQueueMs: 80, BaseOWDMs: 6, JitterMs: 3}, {Name: "cell", CapMbps: 45, MaxQueueMs: 120, BaseOWDMs: 24, JitterMs: 10, RandomLoss: 0.01}}, FlowTraffic{OfferMbps: 40, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{5.0, []FlowLink{{Name: "wifi", CapMbps: 6, MaxQueueMs: 80, BaseOWDMs: 35, JitterMs: 28, RandomLoss: 0.18}, {Name: "cell", CapMbps: 45, MaxQueueMs: 120, BaseOWDMs: 24, JitterMs: 10, RandomLoss: 0.01}}, FlowTraffic{OfferMbps: 40, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{7.5, []FlowLink{{Name: "wifi", CapMbps: 0, MaxQueueMs: 80, BaseOWDMs: 35, JitterMs: 28}, {Name: "cell", CapMbps: 45, MaxQueueMs: 120, BaseOWDMs: 24, JitterMs: 10, RandomLoss: 0.01}}, FlowTraffic{OfferMbps: 40, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{10.0, []FlowLink{{Name: "wifi", CapMbps: 80, MaxQueueMs: 80, BaseOWDMs: 6, JitterMs: 3}, {Name: "cell", CapMbps: 45, MaxQueueMs: 120, BaseOWDMs: 24, JitterMs: 10, RandomLoss: 0.01}}, FlowTraffic{OfferMbps: 40, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
		}, nil},

		{"3Path-PartialSharedBN", true, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 14, JitterMs: 6, SharedGroup: 1},
			{Name: "udp6", CapMbps: 40, MaxQueueMs: 100, BaseOWDMs: 16, JitterMs: 6, SharedGroup: 1},
			{Name: "wifi", CapMbps: 30, MaxQueueMs: 100, BaseOWDMs: 20, JitterMs: 6},
		}, FlowTraffic{OfferMbps: 65, BulkFlows: 8, BulkBytes: 1200}}}, nil},

		{"Pareto-LowBW-1M-VoIP", false, []FlowPhase{{8, []FlowLink{
			{Name: "udp4", CapMbps: 1.0, MaxQueueMs: 200, BaseOWDMs: 30, JitterMs: 8},
		}, FlowTraffic{OfferMbps: 1.5, BulkFlows: 2, BulkBytes: 1000, VoIPHz: 50, VoIPBytes: 80}}}, nil},

		{"Pareto-HighBW-250M", false, []FlowPhase{{5, []FlowLink{
			{Name: "udp4", CapMbps: 250, MaxQueueMs: 100, BaseOWDMs: 12, JitterMs: 2},
		}, FlowTraffic{OfferMbps: 240, BulkFlows: 8, BulkBytes: 1400}}}, nil},

		{"Pareto-FastFB-50ms-Cliff", false, []FlowPhase{
			{2.5, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3, ReportInterval: 50 * time.Millisecond}}, FlowTraffic{OfferMbps: 48, BulkFlows: 2, BulkBytes: 1200}},
			{5.0, []FlowLink{{Name: "udp4", CapMbps: 5, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3, ReportInterval: 50 * time.Millisecond}}, FlowTraffic{OfferMbps: 48, BulkFlows: 2, BulkBytes: 1200}},
			{8.0, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 150, BaseOWDMs: 15, JitterMs: 3, ReportInterval: 50 * time.Millisecond}}, FlowTraffic{OfferMbps: 48, BulkFlows: 2, BulkBytes: 1200}},
		}, nil},

		{"Asymmetric-Handover-D3", false, []FlowPhase{
			{2.5, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 120, BaseOWDMs: 12, ReverseOWDMs: 12, JitterMs: 3}}, FlowTraffic{OfferMbps: 42, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{7.5, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 120, BaseOWDMs: 47, ReverseOWDMs: 17, JitterMs: 3}}, FlowTraffic{OfferMbps: 42, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
			{10.0, []FlowLink{{Name: "udp4", CapMbps: 50, MaxQueueMs: 120, BaseOWDMs: 12, ReverseOWDMs: 12, JitterMs: 3}}, FlowTraffic{OfferMbps: 42, BulkFlows: 4, BulkBytes: 1200, MiceHz: 60, MiceBytes: 80}},
		}, nil},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for trial := range *flowSeeds {
				seed := uint64(4100 + i + trial*1024)
				r := RunFlowSimWithCross(tc.name, tc.phases, tc.cross, tc.multi, true, seed)
				checkFlowReport(t, r, seed)
			}
		})
	}
}
