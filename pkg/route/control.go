package route

import (
	"math"
	"time"

	"losute/pkg/fec"
)

const (
	// MinReportInterval bounds the sampling error of bursts in short windows.
	MinReportInterval = 50 * time.Millisecond
	ReportInterval    = 150 * time.Millisecond
)

type Report struct {
	Delivery, Queue, Jitter, Loss float64
	Standing                      float64 // minimum excess transit time during this report, ms
	RelayCap                      float64 // optional downstream relay bottleneck ceiling, bytes/s (0 = unlimited)
	Burst, Reordered              int
}

// Controller increases the pacing rate only under load and cuts it on
// queue growth. The peer's advertised receive budget is always a hard ceiling.
type Controller struct {
	health              dataHealth
	meter               sendMeter
	rate, previousQueue float64
	smoothed            Sample
	probe               Sample
	// A path that recently built a queue should retain its learned service
	// rate while draining. An idle window is not evidence of extra capacity.
	policed   bool
	service   float64 // observed delivery at a bottleneck, not a negotiated limit
	loaded    bool
	delayed   bool // last loaded report exceeded the path's jitter allowance
	recent    [3]float64
	drainTime time.Duration
	standing  float64
	lastGood  time.Time
	resume    float64
}

const (
	InitialRate   = 64000.0
	cleanJitterMS = 6
	queueBudgetMS = float64(MaxQueue / time.Millisecond)
	probeHeadroom = float64(MaxQueue) / float64(ReportInterval)
)

func (c *Controller) Update(base Sample, f Report, capBps float64) Sample {
	prev := c.smoothed
	// If a path comes back, or both delay and jitter collapse, re-probe
	// rather than carrying a rate learned on the old route indefinitely.
	recovered := base.Up && c.probe.Up && base.RTT+15 < c.probe.RTT*.75 && base.Jitter*2 < c.probe.Jitter
	if c.rate == 0 || !base.Up || !prev.Up || recovered {
		c.rate, c.previousQueue, c.service = InitialRate, 0, 0
		if !prev.Up && base.Up && base.Name == prev.Name {
			c.rate = max(c.rate, c.resume)
		}
		c.loaded, c.delayed, c.policed = false, false, false
		c.recent = [3]float64{}
		c.drainTime = 0
		if recovered {
			f = Report{}
			prev = Sample{}
		}
	}
	c.probe = base
	c.recent = [3]float64{f.Delivery, c.recent[0], c.recent[1]}
	wasLoaded := c.loaded
	// Compare wire load with wire capacity. A receiver cannot report the
	// bytes lost on the way. Bound the correction by actual writes and do
	// not extrapolate when a majority of the data is missing.
	load := f.Delivery / max(.5, 1-f.Loss)
	if c.meter.rate > 0 {
		load = min(load, c.meter.rate)
	}
	c.loaded = load > .72*c.rate
	if f.Delivery > 0 {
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
			// Ordered reads bunch up after retransmissions. Only delay that
			// persists for the entire observation interval is a queue.
			base.Queue = max(0, f.Standing-1.6*base.Jitter)
			f.Queue = f.Standing
		}
		c.adjustRate(&base, prev, f, wasLoaded, load)
		c.previousQueue = base.Queue
		c.standing = f.Standing
	} else {
		c.delayed = false
		c.drainTime, c.standing = 0, 0
		base.Queue = f.Queue * .45
	}
	c.rate = max(2000, c.rate)
	base.Reordered, base.Delivery, base.Rate = f.Reordered, f.Delivery, c.rate
	// A negotiated limit constrains output only. Lifting it should not
	// require re-learning the path from an artificially low pacing rate.
	if capBps > 0 {
		base.Rate = min(base.Rate, capBps)
	}
	if prev.Up && base.Up {
		// Expire only the carried loss. Even one real loss below the
		// repair threshold must still block the noisy-path ramp.
		if carried := prev.Loss * .84; carried >= fec.RepairLossFloor {
			base.Loss = max(base.Loss, carried)
		}
		base.Queue = max(base.Queue, prev.Queue*.82)
		base.Jitter = max(base.Jitter, prev.Jitter*.72)
	}
	c.smoothed = base
	return base
}

func (c *Controller) adjustRate(base *Sample, prev Sample, f Report, wasLoaded bool, load float64) {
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
		c.drainTime = 0
	case c.sharedQueue(*base, f):
		// Keep service proven by two deliveries and actual writes. A loss
		// must drain from this service, not from the pre-competition rate.
		rtt := max(base.RTT, base.MinRTT) / 1000
		if c.loaded {
			increase := float64(MaxPayload+FrameOverhead) * c.meter.period.Seconds() / (rtt * rtt)
			supported := min(c.meter.rate, prev.Delivery, f.Delivery)
			c.service = max(c.service, supported)
			// Above one frame per RTT per RTT, limit extra in-flight bytes
			// to a queue budget over the measurement and response horizon.
			increase = max(increase, supported*float64(MaxQueue)/float64(c.meter.period+base.ResponseBudget()))
			c.rate = min(c.rate+min(c.rate, increase), max(f.Delivery, prev.Delivery)+increase)
		}
	case overBudget || pressure && reliable:
		// A single ordered-stream delivery can include a retransmit stall.
		// Require a second non-empty window before charging it as a queue.
		if !isTCP(base.Name) || sustained || tailDrop || base.Queue > queueBudgetMS {
			c.drain(*base)
		}
	case delayed:
		// Wait for confirmation without reducing the rate.
	case load > .80*c.rate && base.Queue < 6:
		gain := c.growth(*base, prev, f, wasLoaded)
		// A lossy ramp can probe above measured wire service once, but
		// cannot keep compounding past the last supported load.
		if f.Loss > 0 && prev.Loss > 0 {
			limit := load * (1 + max(gain, probeHeadroom))
			c.rate = min(c.rate*(1+gain), max(c.rate, limit))
		} else {
			c.rate *= 1 + gain
		}
	case base.Queue < 4 && c.service == 0 && c.rate < InitialRate:
		c.rate += 350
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

// A drain that lasted longer than the measured queue and a full report
// should clear our backlog. If delivery follows actual writes but the
// standing delay remains, further proportional cuts starve the flow.
func (c *Controller) sharedQueue(v Sample, f Report) bool {
	if isTCP(v.Name) || c.service == 0 || v.MinRTT <= 0 || f.Standing <= queueBudgetMS || f.Loss > 0 || c.meter.rate <= 0 {
		c.drainTime = 0
		return false
	}
	// A growing queue with a new write deficit invalidates the shared-queue
	// inference. Delay variation alone cannot prove that our writes caused it.
	quantum := c.meter.quantum()
	deficit := f.Delivery+quantum < c.meter.rate
	if f.Standing > c.standing+v.Jitter && deficit {
		c.drainTime = 0
		return false
	}
	c.drainTime += c.meter.period
	return c.drainTime > ReportInterval+time.Duration(f.Standing*float64(time.Millisecond))
}

// Count only loss common to both reports as erased wire load. A dropping
// policer has no queue and must prove higher net delivery.
func (c *Controller) confirmedService(prev Sample, f Report) float64 {
	supported := min(f.Delivery, prev.Delivery)
	if c.policed {
		return supported
	}
	supported /= max(.5, 1-min(f.Loss, prev.Loss))
	if c.meter.rate > 0 {
		return min(supported, c.meter.rate)
	}
	return supported
}

// An isolated compressed report cannot erase a learned bottleneck.
func (c *Controller) growth(v, prev Sample, f Report, wasLoaded bool) float64 {
	clearQueue := v.Queue < 3 && c.previousQueue < 3
	if c.service > 0 {
		if c.rate < c.service {
			return min(probeHeadroom, c.service/c.rate-1)
		}
		if !clearQueue {
			return 0
		}
		// One probe outstanding. Over two reports and a return trip,
		// surplus bytes must fit in the existing queue budget.
		horizon := 2*ReportInterval + v.ResponseBudget()
		margin := c.service * float64(MaxQueue) / float64(horizon)
		if c.confirmedService(prev, f) <= c.service+margin/2 {
			return max(0, (c.service+margin)/c.rate-1)
		}
		c.service, c.policed = 0, false
	}
	if clearQueue && v.Jitter < cleanJitterMS && v.Loss < .02 && prev.Up && prev.Loss < .02 && prev.Jitter < cleanJitterMS && wasLoaded {
		// Once near a measured bottleneck, a full doubling would inject a
		// complete report interval of surplus traffic before any feedback.
		if v.MinRTT > 0 && v.ResponseBudget() > 0 && c.recent[2] > 0 {
			return min(1, float64(MaxQueue)/float64(max(c.meter.period/2, v.ResponseBudget())))
		}
		return 1
	}
	const normalGrowth = .08
	impaired := v.Loss > 0 || prev.Loss > 0 || f.Reordered != 0 || prev.Reordered != 0
	// Isolated loss cannot justify an aggressive probe. Repeated evidence
	// of service under load distinguishes sustained loss from a transient.
	steady := c.recent[2] > 0 && (c.meter.rate > 0 || prev.Loss > 0 && f.Loss > 0)
	if !clearQueue || !wasLoaded || !prev.Up || v.Late || prev.Late || v.MinRTT <= 0 || impaired && !steady {
		return normalGrowth
	}
	// Limit acceleration to the fraction of a probe's response budget
	// accounted for by propagation. More variation leaves less headroom.
	jitter := max(v.Jitter, prev.Jitter)
	if f.Queue > max(cleanJitterMS, min(jitter, v.MinRTT)) {
		return normalGrowth
	}
	// At saturation, a single extra report's worth of writes must fit
	// inside the pacer's existing latency budget.
	headroom := probeHeadroom
	v.Jitter, v.RTT = jitter, max(v.RTT, v.MinRTT)
	// Consecutive full writes without a standing queue can probe once
	// per response horizon, even with random erasures on the path.
	if c.recent[2] > 0 && f.Queue < cleanJitterMS && denseSample(c.meter.rate) {
		if f.Loss == 0 && f.Reordered == 0 && f.Jitter < cleanJitterMS && !isTCP(v.Name) {
			// A drained forward path can still have a high RTT deviation
			// from the old queue. Use fresh transit variation for this probe.
			v.Jitter = f.Jitter
		}
		headroom = float64(MaxQueue) / float64(max(MinReportInterval, v.ResponseBudget()))
	}
	fraction := v.MinRTT * float64(time.Millisecond) / float64(v.ResponseBudget())
	return max(normalGrowth, min(headroom, fraction))
}

// With service C and queued delay Q, the outstanding bytes are C*Q.
// Sending at C*T/(T+Q) clears that debt over T+Q, without subtracting
// the same queue from a successively smaller sender rate.
func (c *Controller) drain(v Sample) {
	horizon := float64(ReportInterval / time.Millisecond)
	capacity := max(c.recent[0], c.recent[1], c.recent[2])
	// A full queue with a new service deficit invalidates pre-cliff
	// samples. Once drained, low self-limited delivery is censored.
	if v.Queue > queueBudgetMS && (v.tailDrop || v.Queue > c.previousQueue) {
		capacity = c.recent[0]
	}
	lowerService := v.Queue > queueBudgetMS && capacity < c.service
	if c.service == 0 || v.tailDrop || v.Queue > c.previousQueue+v.Jitter || lowerService {
		c.service, c.policed = min(c.rate, capacity), false
	}
	c.rate = min(c.rate, c.service*horizon/(horizon+v.Queue))
}
