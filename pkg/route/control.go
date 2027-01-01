package route

import (
	"math"
	"math/bits"
	"time"

	"losute/pkg/fec"
)

const (
	// MinReportInterval bounds the sampling error of bursts in short windows.
	MinReportInterval = 50 * time.Millisecond
	ReportInterval    = 150 * time.Millisecond
)

// Receiver measures a sliding 64-packet window on one transport. Recent
// sequence numbers remain provisional while reordered packets can arrive.
type Receiver struct {
	highest, mask, baseline           uint64
	lastArrival                       time.Time
	lastSentMicros                    int64
	bytes, reordered                  int
	reorderDepth                      int
	start                             time.Time
	floor, previous, variation, queue float64
	floorAt                           time.Time
}

type Report struct {
	Delivery, Queue, Jitter, Loss float64
	Burst, Reordered              int
}

func (r *Receiver) Observe(seq uint64, sentMicros int64, size int, at time.Time) {
	if seq <= r.baseline {
		return
	}
	if seq > r.highest {
		r.resume(seq, sentMicros, at)
		r.mask <<= seq - r.highest
		r.highest = seq
		r.lastSentMicros = sentMicros
	} else {
		gap := r.highest - seq
		if gap >= 64 || r.mask&(1<<gap) != 0 {
			return
		}
		r.reordered++
		r.reorderDepth = max(r.reorderDepth, min(24, int(gap)+1))
	}
	r.lastArrival = at
	r.mask |= 1 << (r.highest - seq)
	r.bytes += size
	// A constant clock offset cancels when the minimum transit time is removed.
	transit := float64(at.UnixMicro()-sentMicros) / 1000
	if r.start.IsZero() {
		r.start = at
	}
	if r.floorAt.IsZero() {
		r.previous = transit
	}
	if r.floorAt.IsZero() || transit < r.floor || at.Sub(r.floorAt) > 30*time.Second {
		r.floor = transit
		r.floorAt = at
	}
	r.queue = .80*r.queue + .20*min(2000, transit-r.floor)
	r.variation = .90*r.variation + .10*min(2000, math.Abs(transit-r.previous))
	r.previous = transit
}

// The sequence and delay windows have different evidence for a restart.
// A sparse flow must retain individual losses. A resumed sender can have a
// new propagation delay even when no packets were lost during the pause.
func (r *Receiver) resume(seq uint64, sentMicros int64, at time.Time) {
	const idle = 2 * time.Second
	gap := seq-r.highest > 3
	if !gap && sentMicros-r.lastSentMicros < idle.Microseconds() {
		return
	}
	if r.lastArrival.IsZero() || at.Sub(r.lastArrival) < idle {
		return
	}
	if gap {
		r.baseline, r.highest, r.mask = seq-1, seq-1, 0
		r.reorderDepth = 0
	}
	r.floorAt = time.Time{}
	r.variation, r.queue = 0, 0
}

func (r *Receiver) Snapshot(at time.Time) Report {
	f := Report{Queue: r.queue, Jitter: r.variation, Reordered: r.reordered}
	if !r.start.IsZero() {
		f.Delivery = float64(r.bytes) / max(MinReportInterval, at.Sub(r.start)).Seconds()
	}
	r.start = at
	r.bytes = 0
	r.reordered = 0
	// On a fast path a few milliseconds can span many packets. Widen
	// the grace region from three slots using observed reordering, but
	// always retain the older half of an established sample.
	window := int(min(64, r.highest-r.baseline))
	grace := max(3, min(window/2, r.reorderDepth))
	r.reorderDepth = r.reorderDepth * 3 / 4
	n := window - grace
	if n > 0 {
		mask := r.mask >> grace
		f.Loss = 1 - float64(bits.OnesCount64(mask))/float64(n)
		// Each intersection shortens every run of missing packets by one.
		// Exclude bits beyond the measured window when traffic is sparse.
		for gaps := (^mask) & ((1 << n) - 1); gaps != 0; gaps &= gaps << 1 {
			f.Burst++
		}
	}
	r.queue *= .65
	r.variation *= .8
	return f
}

// Controller increases the pacing rate only under load and cuts it on
// queue growth. The peer's advertised receive budget is always a hard ceiling.
type Controller struct {
	health              dataHealth
	rate, previousQueue float64
	smoothed            Sample
	probe               Sample
	// A path that recently built a queue should retain its learned service
	// rate while draining. An idle window is not evidence of extra capacity.
	service float64 // observed delivery at a bottleneck, not a negotiated limit
	limited int
	loaded  bool
	delayed bool // last loaded report exceeded the path's jitter allowance
	recent  [3]float64
}

const InitialRate = 64000.0

// Keep the established clean-path startup and the noisy-path ramp disjoint.
const cleanJitterMS = 6

func (c *Controller) Update(base Sample, f Report, capBps float64) Sample {
	prev := c.smoothed
	// If a path comes back, or both delay and jitter collapse, re-probe
	// rather than carrying a rate learned on the old route indefinitely.
	recovered := base.Up && c.probe.Up && base.RTT+15 < c.probe.RTT*.75 && base.Jitter*2 < c.probe.Jitter
	if c.rate == 0 || !base.Up || !prev.Up || recovered {
		c.rate, c.previousQueue, c.limited, c.service = InitialRate, 0, 0, 0
		c.loaded, c.delayed = false, false
		c.recent = [3]float64{}
		if recovered {
			f = Report{}
			prev = Sample{}
		}
	}
	c.probe = base
	if c.limited > 0 {
		c.limited--
	}
	c.recent = [3]float64{f.Delivery, c.recent[0], c.recent[1]}
	// Compare each report to the rate actually in force during its
	// window, before this report increases or decreases that rate.
	wasLoaded := c.loaded
	c.loaded = f.Delivery > .72*c.rate
	if f.Delivery > 0 {
		// Large excess data loss plus raw delay can expose a shared
		// bottleneck even when jitter masks the adjusted queue.
		base.tailDrop = f.Queue > 22 && f.Loss > base.Loss+.25
		base.Loss = max(base.Loss, f.Loss)
		base.Jitter = max(base.Jitter, f.Jitter)
		base.Burst = max(base.Burst, f.Burst)
		base.Queue = max(0, f.Queue-1.6*base.Jitter)
		c.adjustRate(&base, prev, f, wasLoaded)
		c.previousQueue = base.Queue
	} else {
		c.delayed = false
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

func (c *Controller) adjustRate(base *Sample, prev Sample, f Report, wasLoaded bool) {
	// A partial feedback window is normal under load. Hold growth only
	// when both delay measurements exceed the path's recent variation.
	confirmed := min(f.Queue, base.RTT-base.MinRTT)
	jitter := max(base.Jitter, prev.Jitter)
	delayed := jitter >= cleanJitterMS && base.MinRTT > 0 && confirmed > jitter &&
		f.Delivery < c.rate && (wasLoaded || c.delayed)
	// Within the receiver's jitter allowance require a second report.
	// An isolated spike must not arm a cooldown or penalize the route.
	backlogged := delayed && (c.delayed || base.Queue > 0)
	c.delayed = delayed
	if backlogged {
		base.Queue = max(base.Queue, confirmed)
	}
	sustained := base.Queue > 10 && c.previousQueue > 8
	tailDrop := f.Loss > .24 && f.Loss > c.probe.Loss+.15 && base.Queue > 2
	pressure := base.Queue > 20 || sustained || tailDrop
	reliable := f.Delivery > 1500 && (base.Jitter < 10 || base.Queue > 35 || backlogged)
	switch {
	case pressure && reliable:
		c.backoff(*base, backlogged)
		if base.Jitter < 10 && base.Loss == 0 {
			c.service = max(f.Delivery, c.recent[1], c.recent[2])
		}
		c.limited = 10
	case delayed:
		// Wait for confirmation without reducing the rate.
	case f.Delivery > .80*c.rate && base.Queue < 6:
		c.rate += max(100, c.rate*c.growth(*base, prev, f, wasLoaded))
	case base.Queue < 4 && c.limited == 0 && c.rate < InitialRate:
		c.rate += 350
	}
}

// Draining a queue does not make the bottleneck disappear. Close half the
// gap to the observed service rate and approach it in small steps. Only two
// consecutive low-delay reports above it justify another fast ramp.
func (c *Controller) growth(v, prev Sample, f Report, wasLoaded bool) float64 {
	clearQueue := v.Queue < 3 && c.previousQueue < 3
	if c.service > 0 && v.Loss < .02 {
		if !clearQueue || min(c.recent[0], prev.Delivery) <= 1.06*c.service {
			return max(.008, min(.12, .5*(c.service/c.rate-1)))
		}
		c.service = 0
	}
	if c.limited > 0 {
		return .018
	}
	if clearQueue && v.Jitter < cleanJitterMS && v.Loss < .02 && prev.Up && prev.Loss < .02 && prev.Jitter < cleanJitterMS && wasLoaded {
		return 1
	}
	const normalGrowth = .08
	if !clearQueue || !wasLoaded || !prev.Up || v.Late || prev.Late || v.MinRTT <= 0 ||
		v.Loss > 0 || prev.Loss > 0 || f.Reordered != 0 || prev.Reordered != 0 {
		return normalGrowth
	}
	// Limit acceleration to the fraction of a probe's response budget
	// accounted for by propagation. More variation leaves less headroom.
	jitter := max(v.Jitter, prev.Jitter)
	if f.Queue > min(jitter, v.MinRTT) || v.RTT-v.MinRTT > jitter {
		return normalGrowth
	}
	// At saturation, a single extra report's worth of writes must fit
	// inside the pacer's existing latency budget.
	headroom := float64(MaxQueue) / float64(ReportInterval)
	v.Jitter, v.RTT = jitter, max(v.RTT, v.MinRTT)
	fraction := v.MinRTT * float64(time.Millisecond) / float64(v.ResponseBudget())
	return max(normalGrowth, min(headroom, fraction))
}

// Use the last three reports to avoid treating the packet count in a
// single feedback window as an exact measurement of a bottleneck.
func (c *Controller) backoff(v Sample, backlogged bool) {
	growing := v.Queue > c.previousQueue+5
	stuck := v.Queue > 20 && v.Queue >= c.previousQueue && (v.Jitter < 8 || backlogged)
	if c.limited > 0 && !growing && !stuck {
		return // A draining path sees less traffic after offloading.
	}
	a, b, d := c.recent[0], c.recent[1], c.recent[2]
	service := max(a, b, d) * .94
	// A partial window after moving traffic to a different writer would
	// depress the mean even though the network delivered every frame.
	partial := v.Loss == 0 && min(a, b, d) < service*.75
	if v.Jitter < 8 && b > 0 && d > 0 && !partial {
		service = (a + b + d) * .33 // 99% of the three-window mean
		if v.Queue > 45 && v.Queue >= c.previousQueue {
			service = min(service, c.rate*.94)
		}
	}
	if c.limited > 0 && v.Queue < 80 {
		service = max(service, c.rate*.965)
	}
	c.rate = min(c.rate, max(5000, service))
}
