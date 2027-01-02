package route

import "time"

func (c *Controller) measureLoad(base Sample, f Report) (bool, float64, bool) {
	// App-limited protection: never let quiet keepalive windows overwrite
	// recent full-rate delivery history with tiny samples.
	appLimited := c.meter.rate > 0 && c.meter.rate < .60*c.rate &&
		f.Queue < cleanJitterMS+1.6*max(base.Jitter, f.Jitter)
	if !appLimited || f.Delivery >= c.recent[0] || c.recent[0] == 0 {
		c.recent = [3]float64{f.Delivery, c.recent[0], c.recent[1]}
	}
	busyHint := c.constrained.Swap(false)
	wasLoaded := c.loaded
	// Compare wire load with wire capacity. A receiver cannot report the
	// bytes lost on the way. Bound the correction by actual writes and do
	// not extrapolate when a majority of the data is missing.
	load := f.Delivery / max(.5, 1-f.Loss)
	if c.meter.rate > 0 {
		load = min(load, c.meter.rate)
	}
	// Distinguish true app-limited bursts (CloudGame I-frames: average send rate
	// is well below pacing rate, yet bursts hit ErrBusy on a zero-queue link)
	// from saturated links where c.meter.rate already equals c.rate.
	appBurstBusy := busyHint && c.meter.rate > 0 && c.meter.rate < .75*c.rate &&
		load > .40*c.rate && f.Queue < cleanJitterMS+1.6*max(base.Jitter, f.Jitter)
	c.loaded = load > .72*c.rate || appBurstBusy
	return wasLoaded, load, appBurstBusy
}

func (c *Controller) observeQueue(base *Sample, f *Report) {
	// Large excess data loss plus raw delay can expose a shared
	// bottleneck even when jitter masks the adjusted queue.
	base.tailDrop = f.Queue > 22 && f.Loss > base.Loss+.25
	base.Loss = max(base.Loss, f.Loss)
	base.Jitter = max(base.Jitter, f.Jitter)
	base.Burst = max(base.Burst, f.Burst)
	// A symmetric increase in propagation appears twice in RTT but
	// only once in one-way transit. Subtract at most the common part
	// present for the entire window. A forward-only queue stays intact.
	if c.meter.rate > 0 && base.MinRTT > 0 && f.Standing > 0 && !base.tailDrop {
		reverse := max(0, base.RTT-base.MinRTT-f.Standing)
		common := min(f.Standing, reverse)
		f.Queue = max(0, f.Queue-common)
		f.Standing -= common
	}
	base.Queue = max(0, f.Queue-1.6*base.Jitter)
	if isTCP(base.Name) {
		// Ordered reads bunch up after retransmissions. Use standing
		// delay unless both sender accounting and RTT confirm a backlog.
		backlog := c.streamBacklog(*base, *f)
		base.Queue = max(backlog, f.Standing-1.6*base.Jitter)
		f.Queue = max(backlog, f.Standing)
	}
}

// A growing TCP queue can still have a zero minimum early in a report.
// Convert excess sent bytes to service time. Neither a compressed sample
// nor a reverse-link delay alone can trigger an early drain.
func (c *Controller) streamBacklog(v Sample, f Report) float64 {
	if f.Delivery <= 0 || c.meter.rate <= f.Delivery+c.meter.quantum() ||
		v.MinRTT <= 0 || v.RTT-v.MinRTT <= max(cleanJitterMS, f.Jitter) {
		return 0
	}
	debt := float64(c.period()) / float64(time.Millisecond) * (c.meter.rate/f.Delivery - 1)
	if confirmed := min(f.Queue, debt) - f.Jitter; confirmed > queueBudgetMS {
		return confirmed
	}
	return 0
}

func (c *Controller) period() time.Duration {
	if c.meter.period > 0 {
		return c.meter.period
	}
	return ReportInterval
}
