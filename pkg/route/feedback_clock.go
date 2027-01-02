package route

import "time"

// Each shorter report needs at least one full frame of resolution
// within the allowed queuing time.
func denseSample(rate float64) bool {
	return rate*MaxQueue.Seconds() >= float64(ReportInterval/MinReportInterval)*float64(MaxPayload+FrameOverhead)
}

// FeedbackClock quantizes path reports to avoid rearming the ticker
// for small RTT changes. Active paths normally allow two response windows.
type FeedbackClock struct{ previous float64 }

func (c *FeedbackClock) Next(v Sample, f Report, alternate bool) time.Duration {
	previous := c.previous
	c.previous = f.Delivery
	if !v.Up || v.Late || v.RTT <= 0 || f.Delivery == 0 {
		return ReportInterval
	}
	budget := v.ResponseBudget()
	// Start a short train on a clean, fast link before a second window
	// has arrived. Otherwise require sustained traffic for two windows.
	if budget <= MinReportInterval/4 && v.Loss == 0 && f.Loss == 0 && f.Reordered == 0 && f.Queue+f.Jitter < 3 && f.Delivery >= .8*InitialRate && f.Delivery > 1.2*previous {
		return MinReportInterval
	}
	// Both reports need a frame of resolution. Steady traffic must
	// also have enough data to support the shortest sampling period.
	if min(previous, f.Delivery)*MaxQueue.Seconds() < float64(MaxPayload+FrameOverhead) {
		return ReportInterval
	}
	if f.Delivery <= previous && !denseSample(f.Delivery) {
		return ReportInterval
	}
	horizon := 2 * budget
	// A faster report lets the sender move work to another transport.
	// Keep the full measurement window when the only action is rate control.
	if alternate && denseSample(min(previous, f.Delivery)) && queueUrgent(v, f) {
		// Growing queues inflate the measured RTT. Feed back within one
		// propagation round trip, bounded by the normal reporting limits.
		horizon = time.Duration(v.MinRTT * float64(time.Millisecond))
	}
	step := max(time.Duration(1), (horizon+MinReportInterval-1)/MinReportInterval)
	return min(ReportInterval, step*MinReportInterval)
}

// TCP masks transport loss. For datagrams, require a run of losses in
// addition to excess delay so isolated wireless losses do not change cadence.
func queueUrgent(v Sample, f Report) bool {
	if v.MinRTT <= 0 || (!isTCP(v.Name) && f.Burst <= 1) {
		return false
	}
	return f.Queue > max(f.Jitter, cleanJitterMS) || v.RTT-v.MinRTT > max(v.Jitter, cleanJitterMS)
}
