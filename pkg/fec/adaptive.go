package fec

import "math"

// LinkStats represents real-time link telemetry feeding the Adaptive FEC controller.
type LinkStats struct {
	LossRate       float64 // 0.0 - 1.0
	MaxBurstLoss   int     // max consecutive packet loss observed recently
	CurrentRTTMs   float64
	MinRTTMs       float64
	JitterMs       float64
	AvailablePaths int
}

// Decision holds the dynamically chosen FEC and multipath redundancy parameters.
type Decision struct {
	DataShards        int  // K
	ParityShards      int  // M
	DuplicateAcrossMP bool // 1+1 duplication across disjoint paths on extreme loss / tiny streams
	CongestionBraked  bool // true if congestion detected (RTT inflation) and FEC growth was capped
}

// RepairLossFloor is the loss rate below which a non-bursty link needs no repairs.
const RepairLossFloor = .005

// Decide derives a redundancy layout from the latest measurements.
// The path controller already smooths loss and queue observations.
func Decide(st LinkStats) Decision {
	d := Decision{DataShards: 4}
	if st.LossRate < RepairLossFloor && st.MaxBurstLoss == 0 {
		return d
	}
	excess := st.CurrentRTTMs - st.MinRTTMs
	if st.MinRTTMs > 1 && excess > 35 && excess/st.MinRTTMs > .65 && st.LossRate > .03 {
		d.CongestionBraked = true
		d.ParityShards = 1
		if st.LossRate > .15 {
			d.DataShards = 6
		}
		return d
	}

	// Cover measured bursts as well as independent losses.
	factor := 2.0
	if st.LossRate > .15 {
		factor = 2.3
	}
	needed := max(1, st.MaxBurstLoss, int(math.Ceil(float64(d.DataShards)*st.LossRate*factor)))
	if st.LossRate >= .08 {
		needed++
	}
	d.ParityShards = min(6, needed)
	d.DuplicateAcrossMP = st.AvailablePaths >= 2 && (st.LossRate >= .12 || st.MaxBurstLoss >= 2 || st.JitterMs >= 30)
	return d
}
