// Package bottleneck compares queue signals independently of path selection.
package bottleneck

import "math"

const (
	window         = 8
	minSamples     = 5
	minCorrelation = 0.58
	minVariance    = 0.6
	minQueue       = 3.5
)

// Signal retains the recent delay changes of one path, in milliseconds.
type Signal struct {
	prevSig   float64
	smoothedQ float64
	deltas    [window]float64
	idx       int
	count     int
	hasPrev   bool
}

// Observe records a new queue delay. The first observation seeds the baseline.
func (t *Signal) Observe(sig float64) {
	if t.hasPrev {
		t.deltas[t.idx] = sig - t.prevSig
		t.idx = (t.idx + 1) % window
		t.count = min(window, t.count+1)
		t.smoothedQ = 0.55*t.smoothedQ + 0.45*sig
	} else {
		t.hasPrev = true
		t.smoothedQ = sig
	}
	t.prevSig = sig
}

// Correlated requires variation and sustained queues on both paths.
func Correlated(a, b *Signal) bool {
	n := min(a.count, b.count)
	if n < minSamples || a.smoothedQ < minQueue || b.smoothedQ < minQueue {
		return false
	}
	var sumA, sumB, sumAA, sumBB, sumAB float64
	for k := range n {
		ia := (a.idx - 1 - k + window) % window
		ib := (b.idx - 1 - k + window) % window
		x, y := a.deltas[ia], b.deltas[ib]
		sumA += x
		sumB += y
		sumAA += x * x
		sumBB += y * y
		sumAB += x * y
	}
	fn := float64(n)
	mA, mB := sumA/fn, sumB/fn
	vA, vB := sumAA/fn-mA*mA, sumBB/fn-mB*mB
	if vA < minVariance || vB < minVariance {
		return false
	}
	corr := (sumAB/fn - mA*mB) / math.Sqrt(vA*vB)
	return corr > minCorrelation
}
