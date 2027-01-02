package route

import "time"

// Each shorter report needs at least one full frame of resolution
// within the allowed queuing time.
func denseSample(rate float64) bool {
	return rate*MaxQueue.Seconds() >= float64(ReportInterval/MinReportInterval)*float64(MaxPayload+FrameOverhead)
}

// FeedbackClock chooses the shortest window that covers a round trip
// in each direction and a useful sample of full-size frames. Quantizing
// by MinReportInterval avoids rearming the ticker on each RTT fluctuation.
type FeedbackClock struct{ previous float64 }

func (c *FeedbackClock) Next(v Sample, f Report) time.Duration {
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
	step := max(time.Duration(1), (2*budget+MinReportInterval-1)/MinReportInterval)
	return min(ReportInterval, step*MinReportInterval)
}
