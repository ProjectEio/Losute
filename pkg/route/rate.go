package route

import (
	"math"
	"time"
)

func (c *Controller) adjustRate(base *Sample, prev Sample, f Report, wasLoaded bool, load float64, busyHint bool) {
	// A partial feedback window is normal under load. Hold growth only
	// when both delay measurements exceed the path's recent variation.
	confirmed := min(f.Queue, base.RTT-base.MinRTT)
	// Both directions of measurement can agree even when the RTT
	// estimator counts a sudden queue as jitter. Use the receiver's
	// independent transit variation to bound that ambiguity.
	excess := min(f.Queue, 2*max(0, base.RTT-base.MinRTT)) - f.Jitter
	overBudget := excess > queueBudgetMS && load < c.rate && c.meter.rate > 0
	if overBudget {
		base.Queue = max(base.Queue, excess)
	}
	jitter := max(base.Jitter, prev.Jitter)
	delayed := jitter >= cleanJitterMS && base.MinRTT > 0 && confirmed > jitter &&
		load < c.rate && (wasLoaded || c.delayed)
	// Within the receiver's jitter allowance require a second report.
	// An isolated spike must not arm a cooldown or penalize the route.
	backlogged := delayed && (c.delayed || base.Queue > 0)
	c.delayed = delayed
	if backlogged {
		base.Queue = max(base.Queue, confirmed)
	}
	sustained := base.Queue > 10 && c.previousQueue > 8
	tailDrop := f.Loss > .24 && f.Loss > c.probe.Loss+.15 && base.Queue > 2
	pressure := base.Queue > 20 || sustained || tailDrop || backlogged && !c.loaded
	reliable := f.Delivery > 1500 && (base.Jitter < 10 || base.Queue > 35 || backlogged)
	switch {
	case c.limitedByLoss(f, prev):
		c.service, c.rate, c.policed = f.Delivery, f.Delivery, true
		c.competition = competitionState{}
		c.serviceProbe = serviceProbe{}
	case c.stepCompetitive(*base, prev, f):
		// Copa-style TCP-friendly AIMD against external CUBIC queues.
		c.serviceProbe = serviceProbe{}
	case overBudget || pressure && reliable:
		c.serviceProbe = serviceProbe{}
		// A single ordered-stream delivery can include a retransmit stall.
		// Require a second non-empty window before charging it as a queue.
		if !isTCP(base.Name) || sustained || tailDrop || base.Queue > queueBudgetMS {
			c.drain(*base)
		}
	case delayed:
		// Wait for confirmation without reducing the rate.
	case c.serviceProbe.stepDown && c.service > 0 && base.Queue >= 3:
		// Single-tick PROBE_DOWN after an unconfirmed service probe clears any
		// small standing queue ripple without ratcheting delay.
		c.serviceProbe = serviceProbe{}
		c.rate = max(2000, c.service*.92)
	case (load > .80*c.rate || (busyHint && load > .40*c.rate) || (base.Jitter >= 12 && base.Queue == 0 && c.previousQueue == 0 && c.meter.rate >= .75*c.rate && load > .58*c.rate)) && base.Queue < 6:
		c.raiseRate(*base, prev, f, wasLoaded, load, busyHint)
	case base.Queue < 4 && c.service == 0 && c.rate < InitialRate:
		c.rate += 350
	}
}

func (c *Controller) raiseRate(base Sample, prev Sample, f Report, wasLoaded bool, load float64, busyHint bool) {
	c.serviceProbe.stepDown = false
	gain := c.growth(base, prev, f, wasLoaded)
	// Boost only verified app-limited bursts (busyHint == appBurstBusy) on
	// a near-zero queue link so cloud-gaming I-frames fit MaxQueue.
	if busyHint && base.Queue < 2 && c.service == 0 && !c.policed {
		gain = max(gain, .25)
	}
	// A lossy ramp can probe above measured wire service once, but
	// cannot keep compounding past the last supported load.
	if f.Loss > 0 && prev.Loss > 0 {
		limit := load * (1 + max(gain, probeHeadroom))
		c.rate = min(c.rate*(1+gain), max(c.rate, limit))
	} else {
		c.rate *= 1 + gain
	}
}

// Successive loss reports without a delivery increase can expose a
// dropping bottleneck even if the path never builds a queue.
func (c *Controller) limitedByLoss(f Report, prev Sample) bool {
	if c.meter.rate <= 0 || prev.Delivery <= 0 || prev.Loss <= 0 || f.Loss <= 0 || f.Standing > 0 && f.Queue > cleanJitterMS {
		return false
	}
	quantum := c.meter.quantum()
	sparse := min(f.Delivery, prev.Delivery)*MaxQueue.Seconds() < float64(MaxPayload+FrameOverhead)
	if sparse || f.Delivery > prev.Delivery+quantum || c.rate <= f.Delivery+quantum {
		return false
	}
	// Use the independent Bernoulli variance bound as a noise scale.
	// Bursts and a smoothed prior make this a guard, not a confidence test.
	variance := .25 * quantum * (1/f.Delivery + 1/prev.Delivery)
	return f.Loss >= .5 && prev.Loss >= .5 || c.loaded && f.Loss-prev.Loss > 3*math.Sqrt(variance)
}

// With service C and queued delay Q, the outstanding bytes are C*Q.
// Sending at C*T/(T+Q) clears that debt over T+Q, without subtracting
// the same queue from a successively smaller sender rate.
func (c *Controller) drain(v Sample) {
	horizon := float64(c.period() / time.Millisecond)
	capacity := max(c.recent[0], c.recent[1], c.recent[2])
	// A full queue with a new service deficit invalidates pre-cliff
	// samples. Once drained, low self-limited delivery is censored.
	if v.Queue > queueBudgetMS && (v.tailDrop || v.Queue > c.previousQueue) {
		capacity = c.recent[0]
	}
	// Never clamp an existing c.service down to our own intentionally lowered
	// draining c.rate (which caused a multi-tick exponential death spiral on
	// fast-feedback cliffs). Only bind to min(c.rate, capacity) when learning
	// a fresh bottleneck (c.service == 0).
	lowerService := v.Queue > queueBudgetMS && capacity > 0 && capacity < c.service
	if c.service == 0 {
		c.service, c.policed = min(c.rate, capacity), false
	} else if v.tailDrop || v.Queue > c.previousQueue+v.Jitter || lowerService {
		if capacity > 0 && (capacity < c.service || v.tailDrop) {
			c.service, c.policed = capacity, false
		}
	}
	target := max(c.service*.35, c.service*horizon/(horizon+v.Queue))
	c.rate = min(c.rate, target)
}
