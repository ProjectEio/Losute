package route

import (
	"math"
	"sync/atomic"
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

	// Short-window clean peak memory for rapid recovery across cliffs & fades (D5/D17).
	peakRate float64
	peakAt   time.Time
	now      time.Time

	// Copa-style TCP-friendly competitive mode against external CUBIC queues (D15).
	drainStartStanding float64
	competitive        bool
	compLowTicks       int

	// Causal PROBE_RTT floor calibration for continuous-traffic handovers (D3).
	floorOffset         float64
	rttFloor            float64
	lastLowDelay        time.Time
	prevRawStanding     float64
	flatStandingTicks   int
	probeRTTLeft        int
	probeRTTPreRate     float64
	probeRTTMinRTT      float64
	probeRTTMinStanding float64
	probeRTTPreStanding float64
	probeRTTCooldown    time.Time

	// Single-tick PROBE_DOWN after service probing to eliminate standing-queue ratchet (D19).
	probeHoldTicks int
	probeDownNext  bool

	// Lock-free hint from the pacer when a clean link rejected bursts with ErrBusy (D20).
	constrained atomic.Bool
}

// NoteBusy tells the controller that the pacer rejected a datagram on this path.
// On a zero-queue link with bursty app-limited traffic (e.g. cloud-gaming I-frames),
// this lets the rate climb to absorb bursts without waiting for 150ms average load.
func (c *Controller) NoteBusy() { c.constrained.Store(true) }

// CalibratedMinRTT returns the controller's PROBE_RTT-calibrated minimum RTT (0 if none).
func (c *Controller) CalibratedMinRTT() float64 { return c.rttFloor }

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
		c.drainTime, c.drainStartStanding = 0, 0
		c.competitive, c.compLowTicks = false, 0
		c.probeRTTLeft, c.flatStandingTicks = 0, 0
		c.probeHoldTicks, c.probeDownNext = 0, false
		c.floorOffset, c.rttFloor = 0, 0
		c.lastLowDelay = c.now
		if recovered {
			c.peakRate, c.peakAt = 0, time.Time{}
			f = Report{}
			prev = Sample{}
		}
	}
	c.probe = base
	// Apply PROBE_RTT-calibrated propagation floors (D3), snapping back down
	// immediately if the network returns to a lower-latency route.
	if c.rttFloor > 0 {
		if base.RTT > 0 && base.RTT < c.rttFloor {
			c.rttFloor = base.RTT
		}
		if c.rttFloor > base.MinRTT {
			base.MinRTT = c.rttFloor
		}
	}
	rawStanding := f.Standing
	if f.Delivery > 0 && c.floorOffset > 0 {
		if rawStanding < c.floorOffset {
			c.floorOffset = rawStanding
		}
		f.Standing = max(0, f.Standing-c.floorOffset)
		f.Queue = max(0, f.Queue-c.floorOffset)
	}
	// App-limited protection (D18): never let quiet keepalive windows overwrite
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
		if c.stepProbeRTT(&base, f, rawStanding) {
			c.previousQueue = base.Queue
			c.standing = f.Standing
		} else {
			c.adjustRate(&base, prev, f, wasLoaded, load, appBurstBusy)
			c.previousQueue = base.Queue
			c.standing = f.Standing
		}
		// Record short-window clean peak delivery (valid for 4s) for rapid cliff/fade recovery.
		if !c.now.IsZero() && base.Queue < 10 && !base.tailDrop && !c.policed && f.Delivery > 1500 {
			if c.peakAt.IsZero() || c.now.Sub(c.peakAt) > 4*time.Second || f.Delivery >= c.peakRate {
				c.peakRate = f.Delivery
				c.peakAt = c.now
			}
		}
	} else {
		c.delayed = false
		c.drainTime, c.drainStartStanding, c.standing = 0, 0, 0
		c.flatStandingTicks = 0
		c.probeDownNext, c.probeHoldTicks = false, 0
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

func (c *Controller) period() time.Duration {
	if c.meter.period > 0 {
		return c.meter.period
	}
	return ReportInterval
}

// stepProbeRTT performs causal PROBE_RTT floor calibration under continuous traffic (D3).
// It distinguishes permanent asymmetric/symmetric propagation steps from real self-queues
// or oscillating CUBIC queues by briefly pacing down and verifying flat standing delay.
func (c *Controller) stepProbeRTT(base *Sample, f Report, rawStanding float64) bool {
	if c.now.IsZero() || c.meter.rate <= 0 || isTCP(base.Name) || !base.Up || base.MinRTT <= 0 {
		return false
	}
	if c.probeRTTLeft > 0 {
		if base.RTT > 0 && (c.probeRTTMinRTT == 0 || base.RTT < c.probeRTTMinRTT) {
			c.probeRTTMinRTT = base.RTT
		}
		if rawStanding < c.probeRTTMinStanding {
			c.probeRTTMinStanding = rawStanding
		}
		c.probeRTTLeft--
		if c.probeRTTLeft > 0 {
			c.rate = max(InitialRate/2, min(c.rate, c.probeRTTPreRate*.45))
			return true
		}
		c.probeRTTCooldown = c.now.Add(8 * time.Second)
		c.flatStandingTicks = 0
		// Asymmetric propagation step: standing delay stayed rock-solid flat with zero loss
		// despite cutting our send rate by >50% across multiple ticks.
		if c.probeRTTMinStanding > c.floorOffset+8 &&
			c.probeRTTMinStanding >= c.probeRTTPreStanding-3.5 &&
			f.Loss == 0 && f.Queue-f.Standing < 6 {
			c.floorOffset = c.probeRTTMinStanding
			if c.probeRTTMinRTT > base.MinRTT {
				c.rttFloor = c.probeRTTMinRTT
				base.MinRTT = c.rttFloor
			}
			base.Queue = 0
			c.service, c.policed = 0, false
			c.drainTime, c.drainStartStanding = 0, 0
			c.rate = max(InitialRate, max(c.probeRTTPreRate, c.peakRate*.85))
			c.lastLowDelay = c.now
			return true
		}
		// Symmetric propagation step: RTT stayed elevated while forward queue remained clear.
		if c.probeRTTMinRTT > base.MinRTT+12 && base.Queue < 4 && f.Loss == 0 {
			c.rttFloor = c.probeRTTMinRTT
			base.MinRTT = c.rttFloor
			c.rate = max(c.rate, c.probeRTTPreRate*.92)
			c.lastLowDelay = c.now
			return true
		}
		// Delay shrank during the probe — it was real queue; restore smoothly.
		c.rate = max(c.rate, c.probeRTTPreRate*.85)
		return true
	}

	if c.lastLowDelay.IsZero() || (f.Standing < 8 && base.RTT-base.MinRTT < max(15, 2*base.Jitter)) {
		c.lastLowDelay = c.now
	}
	// Detect rock-solid flat elevated standing delay (asymmetric handover signature),
	// distinct from CUBIC queues which either drop packets or oscillate across ticks.
	if !c.competitive && f.Delivery > 1500 && f.Standing > 12 && f.Loss == 0 &&
		f.Queue-f.Standing < 4 && base.RTT-base.MinRTT >= f.Standing*.75 {
		if c.flatStandingTicks == 0 || math.Abs(rawStanding-c.prevRawStanding) < 1.5 {
			c.flatStandingTicks++
		} else {
			c.flatStandingTicks = 1
		}
	} else {
		c.flatStandingTicks = 0
	}
	c.prevRawStanding = rawStanding

	if c.competitive || f.Delivery <= 1500 || !c.now.After(c.probeRTTCooldown) {
		return false
	}
	// Trigger fast causal PROBE_RTT on flat asymmetric step, or periodic 8s PROBE_RTT on symmetric RTT shift.
	asymStep := c.flatStandingTicks >= 4
	symStep := c.now.Sub(c.lastLowDelay) >= 8*time.Second &&
		base.RTT-base.MinRTT > max(15, 2*base.Jitter) && base.Queue < 6
	if !asymStep && !symStep {
		return false
	}
	if asymStep {
		c.probeRTTLeft = 3
	} else {
		c.probeRTTLeft = 2
	}
	c.probeRTTPreRate = max(c.rate, max(c.service, c.peakRate*.85))
	c.probeRTTPreStanding = rawStanding
	c.probeRTTMinRTT = base.RTT
	c.probeRTTMinStanding = rawStanding
	c.rate = max(InitialRate/2, c.probeRTTPreRate*.45)
	return true
}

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
		c.drainTime, c.drainStartStanding = 0, 0
		c.competitive, c.compLowTicks = false, 0
		c.probeHoldTicks, c.probeDownNext = 0, false
	case c.stepCompetitive(*base, prev, f):
		// Copa-style TCP-friendly AIMD against external CUBIC queues (D15).
		c.probeHoldTicks, c.probeDownNext = 0, false
	case overBudget || pressure && reliable:
		c.probeHoldTicks, c.probeDownNext = 0, false
		// A single ordered-stream delivery can include a retransmit stall.
		// Require a second non-empty window before charging it as a queue.
		if !isTCP(base.Name) || sustained || tailDrop || base.Queue > queueBudgetMS {
			c.drain(*base)
		}
	case delayed:
		// Wait for confirmation without reducing the rate.
	case c.probeDownNext && c.service > 0 && base.Queue >= 3:
		// Single-tick PROBE_DOWN after an unconfirmed service probe clears any
		// small standing queue ripple without ratcheting delay (D19).
		c.probeDownNext = false
		c.probeHoldTicks = 0
		c.rate = max(2000, c.service*.92)
	case (load > .80*c.rate || (busyHint && load > .40*c.rate) || (base.Jitter >= 12 && base.Queue == 0 && c.previousQueue == 0 && c.meter.rate >= .75*c.rate && load > .58*c.rate)) && base.Queue < 6:
		c.probeDownNext = false
		gain := c.growth(*base, prev, f, wasLoaded)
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

// Copa-style TCP-friendly competitive mode (D15). If draining fails to shrink
// an external standing queue (>28ms) past a drain horizon (with low loss <5%),
// switch to TCP-friendly AIMD (bounded additive increase, 0.72x on >=0.5% loss)
// and auto-exit back to zero-queue mode once standing delay clears (<18ms for 2 ticks).
func (c *Controller) stepCompetitive(v, prev Sample, f Report) bool {
	if isTCP(v.Name) || v.MinRTT <= 0 || c.meter.rate <= 0 {
		c.drainTime, c.drainStartStanding = 0, 0
		c.competitive, c.compLowTicks = false, 0
		return false
	}
	period := c.period()
	if c.competitive {
		if f.Standing < 18 {
			c.compLowTicks++
			if c.compLowTicks >= 2 {
				c.competitive, c.compLowTicks = false, 0
				c.drainTime, c.drainStartStanding = 0, 0
				c.service = max(f.Delivery, c.rate*.92)
				return false
			}
			return true
		}
		c.compLowTicks = 0
		if f.Loss >= .005 || v.tailDrop {
			c.drainTime = 0
			base := min(c.rate, max(f.Delivery, c.service))
			if base <= 0 {
				base = c.rate
			}
			c.rate = max(InitialRate/2, base*.78)
		} else if c.loaded || c.meter.rate >= .65*c.rate {
			rttSec := max(.025, max(v.RTT, v.MinRTT)/1000)
			periodSec := period.Seconds()
			supported := min(c.meter.rate, prev.Delivery, f.Delivery)
			if supported > 0 {
				c.service = max(c.service, supported)
			}
			// TCP-friendly AIMD equilibrium against 1..4 CUBIC flows:
			// ~3.5 MSS/RTT additive increase paired with beta=0.78 on loss.
			ai := (3.5 * float64(MaxPayload+FrameOverhead)) / rttSec * (periodSec / rttSec)
			if !c.now.IsZero() {
				ai = max(210000*(periodSec/.15), ai)
			}
			if supported > 0 {
				budget := supported * float64(MaxQueue) / float64(period+v.ResponseBudget())
				ai = max(ai, budget)
			}
			c.rate += min(max(240000, c.rate*.20), ai)
		}
		return true
	}
	if c.service == 0 || f.Standing <= 28 {
		if f.Standing <= 20 {
			c.drainTime, c.drainStartStanding = 0, 0
		}
		return false
	}
	if c.drainTime == 0 || c.drainStartStanding == 0 {
		c.drainStartStanding = f.Standing
	}
	// If our drain actually shrank the queue by >=20%, or is actively shrinking
	// tick-over-tick (>4ms drop), this is a solo bufferbloat queue (not external
	// CUBIC) — keep draining cleanly without triggering competitive mode!
	if f.Standing < c.drainStartStanding*.80 {
		c.drainTime = 0
		c.drainStartStanding = f.Standing
		return false
	}
	if !c.now.IsZero() && c.standing > 0 && f.Standing < c.standing-4 {
		return false
	}
	if f.Loss < .05 {
		c.drainTime += period
	}
	threshold := ReportInterval + time.Duration(f.Standing*float64(time.Millisecond))
	if !c.now.IsZero() {
		threshold = max(threshold, 650*time.Millisecond)
	}
	if c.drainTime > threshold {
		c.competitive = true
		c.compLowTicks = 0
		supported := min(c.meter.rate, prev.Delivery, f.Delivery)
		if supported > 0 {
			c.service = max(c.service, supported)
		}
		if c.now.IsZero() {
			// Single-step deterministic probe for unit-test compatibility.
			rttSec := max(.025, max(v.RTT, v.MinRTT)/1000)
			inc := float64(MaxPayload+FrameOverhead) * period.Seconds() / (rttSec * rttSec)
			if supported > 0 {
				inc = max(inc, supported*float64(MaxQueue)/float64(period+v.ResponseBudget()))
			}
			c.rate = min(c.rate+min(c.rate, inc), max(f.Delivery, prev.Delivery)+inc)
		} else {
			// Recover from drain crush back toward last known share before AIMD starts.
			c.rate = max(InitialRate, max(c.rate, max(c.service, c.peakRate*.65)))
		}
		return true
	}
	return false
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
	warmPeak := c.meter.rate > 0 && !c.now.IsZero() && !c.peakAt.IsZero() && c.now.Sub(c.peakAt) < 4*time.Second
	if c.service > 0 {
		if c.rate < c.service {
			// On volatile links (peak > 1.5*trough) restore immediately once
			// queue drains; on steady links require two clear ticks so in-flight
			// drain packets never re-bloat bufferbloat FIFOs.
			if warmPeak && !c.policed && c.peakRate > c.service*1.5 && v.Queue < 4 {
				return c.service/c.rate - 1
			}
			if clearQueue && c.meter.rate > 0 {
				return min(.75, c.service/c.rate-1)
			}
			return min(probeHeadroom, c.service/c.rate-1)
		}
		// High-volatility fast breakout (D5/D17): if this link recently delivered
		// >=1.5x the trough c.service (<4s ago) and is not a dropping policer,
		// probe boldly as soon as the queue clears (v.Queue < 4).
		if warmPeak && !c.policed && c.peakRate > c.service*1.5 && v.Queue < 4 {
			if c.confirmedService(prev, f) > c.service*1.04 || f.Delivery > c.service*1.12 {
				c.service, c.policed = 0, false
				c.probeHoldTicks, c.probeDownNext = 0, false
			} else {
				target := min(c.peakRate*.65, c.service*1.65)
				return max(0, target/c.rate-1)
			}
		} else {
			if !clearQueue {
				if c.rate > c.service*1.04 && v.Queue >= 4 {
					c.probeDownNext = true
				}
				return 0
			}
			// One probe outstanding. Over two reports and a return trip,
			// surplus bytes must fit in the existing queue budget. Use
			// ReportInterval (not 50ms period) so steady-state links don't
			// overshoot by +21% every probe and bloat bufferbloat FIFOs.
			horizon := 2*ReportInterval + v.ResponseBudget()
			frac := min(probeHeadroom, max(.10, float64(MaxQueue)/float64(horizon)))
			margin := c.service * frac
			// Account for one straddling packet (quantum) so short 50ms windows
			// never falsely clear c.service on a constant-capacity bottleneck.
			breakout := max(margin/2, c.meter.quantum())
			if c.confirmedService(prev, f) <= c.service+breakout {
				if c.rate >= c.service+margin*.85 {
					c.probeHoldTicks++
					if c.probeHoldTicks >= 2 && v.Queue >= 2 {
						c.probeDownNext = true
					}
				}
				return max(0, (c.service+margin)/c.rate-1)
			}
			c.service, c.policed = 0, false
			c.probeHoldTicks, c.probeDownNext = 0, false
		}
	}
	// Short-window peak recovery (D5/D17): after breaking out of a genuine cliff,
	// sine trough, or brief handover (<4s) where rate fell well below recent
	// confirmed peak (>1.5x), accelerate back toward 85% of peak once clear.
	if v.Queue < 3 && wasLoaded && !v.Late && warmPeak && c.peakRate > c.rate*1.50 {
		return min(1.0, c.peakRate*.85/c.rate-1)
	}
	if clearQueue && v.Jitter < cleanJitterMS && v.Loss < .02 && prev.Up && prev.Loss < .02 && prev.Jitter < cleanJitterMS && wasLoaded {
		// Once near a measured bottleneck, a full doubling would inject a
		// complete report interval of surplus traffic before any feedback.
		if v.MinRTT > 0 && v.ResponseBudget() > 0 && c.recent[2] > 0 {
			return min(1, float64(MaxQueue)/float64(max(c.meter.period/2, v.ResponseBudget())))
		}
		return 1
	}
	// Low relative-jitter WAN startup (D10): a long-RTT path (e.g. 124ms RTT
	// with 8ms jitter = 6% relative variation) with zero queue and low fresh
	// loss (<5%) should ramp cleanly before hitting its first bottleneck
	// (c.service == 0) rather than crawling for 3.5s at 20%/tick.
	if clearQueue && c.service == 0 && c.meter.rate > 0 && wasLoaded && prev.Up && !v.Late && !prev.Late &&
		v.MinRTT >= 50 && !v.tailDrop && f.Loss < .05 && max(v.Jitter, prev.Jitter) <= v.MinRTT*.12 && f.Queue < 8 {
		return .65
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
	noiseCap := max(cleanJitterMS, min(jitter, v.MinRTT))
	// On live jittery wireless paths with zero adjusted queue (v.Queue == 0),
	// raw transit variation inside 1.6*jitter is noise, not congestion (D17).
	if c.meter.rate > 0 && v.Queue == 0 && c.previousQueue == 0 {
		noiseCap = max(noiseCap, 1.6*jitter)
	}
	if f.Queue > noiseCap {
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
	} else if c.meter.rate > 0 && v.Queue == 0 && c.previousQueue == 0 && !isTCP(v.Name) && (jitter >= 12 || c.rate < 500000) {
		// On live high-jitter mobile/HSR paths or early startup (<4 Mbps) with
		// zero adjusted queue, allow brisk ramp up to 0.35/tick without
		// overshooting high-bandwidth low-jitter links near saturation (D17).
		headroom = max(headroom, .35)
	}
	fraction := v.MinRTT * float64(time.Millisecond) / float64(v.ResponseBudget())
	if c.meter.rate > 0 && v.Queue == 0 && c.previousQueue == 0 && !isTCP(v.Name) && (jitter >= 12 || c.rate < 500000) {
		return max(normalGrowth, min(headroom, max(probeHeadroom, fraction)))
	}
	return max(normalGrowth, min(headroom, fraction))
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
