package route

import (
	"math"
	"time"
)

// The report includes every sequence that has left the reorder grace region.
// Retiring a slot folds its contribution into the prefix before it is reused.
// The bitset bounds reorder tolerance, not the size of the sample.
type lossCount struct {
	expected, received, run, longest uint64
}

func (c *lossCount) miss(n uint64) {
	c.expected += n
	c.run += n
	c.longest = max(c.longest, c.run)
}

func (c *lossCount) record(ok bool) {
	if !ok {
		c.miss(1)
		return
	}
	c.run = 0
	c.expected++
	c.received++
}

type receiveWindow struct {
	highest, base    uint64
	seen             [seenBits / 64]uint64
	prefix           lossCount
	depth, reordered int
}

func (w *receiveWindow) has(seq uint64) bool {
	i := seq % seenBits
	return w.seen[i/64]&(1<<(i%64)) != 0
}

func (w *receiveWindow) shift(seq uint64) {
	// Account for a discontinuity in bounded work, even after a long outage.
	if seq-w.highest >= seenBits {
		for w.base < w.highest {
			w.base++
			w.prefix.record(w.has(w.base))
		}
		w.prefix.miss(seq - w.highest - seenBits)
		w.base = seq - seenBits
		clear(w.seen[:])
	} else {
		for i := w.highest; i < seq; {
			i++
			if i-w.base > seenBits {
				w.base++
				w.prefix.record(w.has(w.base))
			}
			slot := i % seenBits
			w.seen[slot/64] &^= 1 << (slot % 64)
		}
	}
	w.highest = seq
}

func (w *receiveWindow) accept(seq uint64) bool {
	if seq <= w.base {
		return false
	}
	if seq > w.highest {
		w.shift(seq)
	} else {
		if w.has(seq) {
			return false
		}
		w.reordered++
		w.depth = max(w.depth, int(w.highest-seq)+1)
	}
	i := seq % seenBits
	w.seen[i/64] |= 1 << (i % 64)
	return true
}

func (w *receiveWindow) report() Report {
	f := Report{Reordered: w.reordered}
	w.reordered = 0
	grace := max(3, min(int((w.highest-w.base)/2), w.depth))
	w.depth = w.depth * 3 / 4
	if w.highest-w.base <= uint64(grace) {
		return f
	}
	// Retire once at report time, even if the next window is idle or
	// contains only late arrivals. The grace region remains mutable.
	end := w.highest - uint64(grace)
	stats := w.prefix
	for w.base < end {
		w.base++
		stats.record(w.has(w.base))
	}
	w.prefix = lossCount{}
	f.Loss = 1 - float64(stats.received)/float64(stats.expected)
	f.Burst = int(min(stats.longest, 255))
	return f
}

// Receiver measures wire delivery, delay above the path minimum and variation.
// A standing queue must not silently become the propagation delay on a timer.
type Receiver struct {
	window                                     receiveWindow
	start, lastArrival                         time.Time
	lastSentMicros                             int64
	bytes                                      int
	floor, previous, variation, queue, minimum float64
}

func (r *Receiver) Observe(seq uint64, sentMicros int64, size int, at time.Time) {
	w := &r.window
	fresh := seq > w.highest
	idle := r.lastArrival.IsZero()
	if fresh && !idle && at.Sub(r.lastArrival) >= PathIdle {
		gap := seq-w.highest > 3
		idle = gap || sentMicros-r.lastSentMicros >= PathIdle.Microseconds()
		if gap {
			*w = receiveWindow{base: seq - 1, highest: seq - 1}
		}
	}
	if !w.accept(seq) {
		return
	}
	if fresh {
		r.lastSentMicros = sentMicros
	}
	r.lastArrival = at

	if r.start.IsZero() {
		r.start = at
	}
	transit := float64(at.UnixMicro()-sentMicros) / 1000
	if idle {
		r.floor, r.previous = transit, transit
		r.variation, r.queue = 0, 0
	}
	if r.bytes == 0 || idle || transit < r.minimum {
		r.minimum = transit
	}
	r.bytes += size
	r.floor = min(r.floor, transit)
	r.queue = .8*r.queue + .2*min(PathIdle.Seconds()*1000, transit-r.floor)
	r.variation = .9*r.variation + .1*min(PathIdle.Seconds()*1000, math.Abs(transit-r.previous))
	r.previous = transit
}

const PathIdle = 2 * time.Second

func (r *Receiver) Snapshot(at time.Time) Report {
	f := r.window.report()
	f.Queue, f.Jitter = r.queue, r.variation
	if r.bytes > 0 {
		f.Standing = max(0, r.minimum-r.floor)
	}
	if !r.start.IsZero() {
		f.Delivery = float64(r.bytes) / max(MinReportInterval, at.Sub(r.start)).Seconds()
	}
	r.start, r.bytes = at, 0
	r.queue *= .65
	r.variation *= .8
	return f
}
