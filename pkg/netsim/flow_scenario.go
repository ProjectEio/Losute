package netsim

import "time"

// FlowLink describes one physical transport path in a packet-level simulation.
// Paths with the same positive SharedGroup contend for a single FIFO queue
// (modeling IPv4+IPv6 sharing one cellular radio or ISP uplink).
type FlowLink struct {
	Name         string
	CapMbps      float64
	MaxQueueMs   float64
	BaseOWDMs    float64
	ReverseOWDMs float64 // optional reverse-path propagation OWD (defaults to BaseOWDMs when 0)
	JitterMs     float64
	SpikeProb    float64
	SpikeMs      float64
	RandomLoss   float64
	BurstEnter   float64
	BurstStay    float64
	IsTCP        bool
	SharedGroup  int
	MTU          int

	// Zero-queue Token-Bucket carrier policer (hard throttle without queuing).
	PolicerMbps    float64
	PolicerBurstKB float64

	// Continuous high-volatility wave & radio handover physics.
	WaveAmpMbps    float64
	WavePeriodSec  float64
	OWDWaveAmpMs   float64
	HandoverEveryS float64
	HandoverDurMs  float64
	MicrowaveBurst bool

	// Reverse-path feedback report channel impairment.
	FeedbackDelayMs float64
	FeedbackLoss    float64
	ReportInterval  time.Duration

	// ChannelSetup models signal exchange and the payload check. With a
	// positive duration the base path starts warm and numbered siblings
	// become eligible only after negotiation finishes.
	ChannelSetup time.Duration
}

// FlowTraffic describes offered bulk, interactive (mice/VoIP), cloud-gaming
// video frame bursts, and ON-OFF app-limited workloads.
type FlowTraffic struct {
	OfferMbps float64
	BulkFlows int
	BulkBytes int
	MiceHz    float64
	MiceBytes int

	VoIPHz    float64
	VoIPBytes int

	VideoFPS       float64
	VideoPFrameKB  float64
	VideoIFrameKB  float64
	VideoIFrameSec float64

	OnSec            float64
	OffSec           float64
	OffKeepaliveKbps float64
}

// FlowCrossTraffic configures external competing traffic (TCP CUBIC or UDP)
// contending for the same physical FIFO queue on LinkIndex.
type FlowCrossTraffic struct {
	LinkIndex  int
	CubicFlows int
	UDPConstM  float64
	UDPBurstM  float64
}

// FlowPhase specifies link conditions and traffic until UntilSec.
type FlowPhase struct {
	UntilSec float64
	Links    []FlowLink
	Traffic  FlowTraffic
}

// FlowReport summarizes packet-level end-to-end, efficiency, fairness,
// multipath, and QoS metrics.
type FlowReport struct {
	Name                     string
	DurationSec              float64
	GoodputMbps              float64
	WireMbps                 float64
	CapAvgMbps               float64
	UtilPct                  float64
	WireEffPct               float64
	Power                    float64
	PacerDropPct             float64
	E2ELossPct               float64
	Recovered                int
	OOOPct                   float64
	MaxOOOGap                int
	P50Ms                    float64
	P95Ms                    float64
	P99Ms                    float64
	MaxQMs                   float64
	MiceDropPct              float64
	MiceP95Ms                float64
	CrossMbps                float64
	JainFair                 float64
	PathShares               string
	Sent                     int
	Delivered                int
	PhaseBytes               []int
	VoiceDropPct, VoiceP95Ms float64
}
