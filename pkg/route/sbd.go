package route

import (
	"math"
	"time"
)

const (
	sbdWindow    = 8
	sbdMinSample = 5
	sbdCorrHigh  = 0.58
	sbdMinVar    = 0.6
	sbdMinQueue  = 3.5
)

type sbdTrack struct {
	name      string
	prevSig   float64
	smoothedQ float64
	deltas    [sbdWindow]float64
	idx       int
	count     int
	hasPrev   bool
	lastAt    time.Time
}

// SharedBottleneck implements lightweight RFC 8382-style Shared Bottleneck
// Detection (SBD) across a peer's concurrent transports by correlating
// one-way queue/RTT variations. When two paths traverse the same physical
// radio or ISP uplink, SBD couples their aggregate rate ceiling and suppresses
// counter-productive cross-path duplication onto the same bottleneck.
type SharedBottleneck struct {
	tracks  [maxPaths]sbdTrack
	coupled [maxPaths][maxPaths]bool
	hits    [maxPaths][maxPaths]uint8
	misses  [maxPaths][maxPaths]uint8
	nTracks int
}

func (s *SharedBottleneck) slot(name string) int {
	for i := range s.nTracks {
		if s.tracks[i].name == name {
			return i
		}
	}
	if s.nTracks < maxPaths {
		i := s.nTracks
		s.nTracks++
		s.tracks[i] = sbdTrack{name: name}
		return i
	}
	// Replace the stalest slot.
	oldest := 0
	for i := 1; i < maxPaths; i++ {
		if s.tracks[i].lastAt.Before(s.tracks[oldest].lastAt) {
			oldest = i
		}
	}
	s.tracks[oldest] = sbdTrack{name: name}
	for k := range maxPaths {
		s.coupled[oldest][k], s.coupled[k][oldest] = false, false
		s.hits[oldest][k], s.hits[k][oldest] = 0, 0
		s.misses[oldest][k], s.misses[k][oldest] = 0, 0
	}
	return oldest
}

// Observe ingests the latest per-path samples and updates pairwise shared
// bottleneck classifications with fast entry and clean decoupling hysteresis.
func (s *SharedBottleneck) Observe(now time.Time, samples []Sample) {
	var updated [maxPaths]bool
	for _, v := range samples {
		if !v.Up || v.Stalled || v.Name == "" {
			continue
		}
		i := s.slot(v.Name)
		t := &s.tracks[i]
		if !now.IsZero() && !t.lastAt.IsZero() && now.Sub(t.lastAt) < MinReportInterval/2 {
			continue
		}
		sig := v.Queue
		if v.MinRTT > 0 {
			sig = max(sig, max(0, v.RTT-v.MinRTT))
		}
		if t.hasPrev {
			t.deltas[t.idx%sbdWindow] = sig - t.prevSig
			t.idx++
			if t.count < sbdWindow {
				t.count++
			}
			t.smoothedQ = 0.55*t.smoothedQ + 0.45*sig
		} else {
			t.hasPrev = true
			t.smoothedQ = sig
		}
		t.prevSig = sig
		t.lastAt = now
		updated[i] = true
	}

	for i := 0; i < s.nTracks; i++ {
		for j := i + 1; j < s.nTracks; j++ {
			if !updated[i] && !updated[j] {
				continue
			}
			if !now.IsZero() && (now.Sub(s.tracks[i].lastAt) > 2*time.Second || now.Sub(s.tracks[j].lastAt) > 2*time.Second) {
				s.coupled[i][j], s.coupled[j][i] = false, false
				s.hits[i][j], s.misses[i][j] = 0, 0
				continue
			}
			if s.correlate(&s.tracks[i], &s.tracks[j]) {
				s.misses[i][j] = 0
				if s.hits[i][j] < 6 {
					s.hits[i][j]++
				}
				if s.hits[i][j] >= 2 {
					s.coupled[i][j], s.coupled[j][i] = true, true
				}
			} else {
				s.misses[i][j]++
				if s.hits[i][j] > 0 {
					s.hits[i][j]--
				}
				if s.misses[i][j] >= 3 {
					s.coupled[i][j], s.coupled[j][i] = false, false
					s.hits[i][j] = 0
				}
			}
		}
	}
}

func (s *SharedBottleneck) correlate(a, b *sbdTrack) bool {
	n := min(a.count, b.count)
	if n < sbdMinSample || a.smoothedQ < sbdMinQueue || b.smoothedQ < sbdMinQueue {
		return false
	}
	var sumA, sumB, sumAA, sumBB, sumAB float64
	for k := range n {
		ia := (a.idx - 1 - k + sbdWindow*2) % sbdWindow
		ib := (b.idx - 1 - k + sbdWindow*2) % sbdWindow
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
	if vA < sbdMinVar || vB < sbdMinVar {
		return false
	}
	corr := (sumAB/fn - mA*mB) / math.Sqrt(vA*vB)
	return corr > sbdCorrHigh
}

// Coupled reports whether two named paths are currently classified as sharing
// one physical bottleneck.
func (s *SharedBottleneck) Coupled(a, b string) bool {
	if a == "" || b == "" || a == b {
		return false
	}
	ia, ib := -1, -1
	for i := range s.nTracks {
		if s.tracks[i].name == a {
			ia = i
		}
		if s.tracks[i].name == b {
			ib = i
		}
	}
	return ia >= 0 && ib >= 0 && s.coupled[ia][ib]
}

// Apply annotates Plan.SharedGroup, suppresses cross-path duplication when all
// plan paths share one physical bottleneck, and applies a coupled aggregate
// ceiling when a coupled group's combined pacing rate overshoots delivery.
func (s *SharedBottleneck) Apply(p *Plan) {
	n := len(p.Paths)
	if n == 0 {
		return
	}
	var group [maxPaths]uint8
	for i := range n {
		group[i] = uint8(i + 1)
	}
	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if s.Coupled(p.Paths[i].Name, p.Paths[j].Name) {
				old, dst := group[j], group[i]
				for k := range n {
					if group[k] == old {
						group[k] = dst
					}
				}
			}
		}
	}
	p.SharedGroup = group
	if n < 2 {
		return
	}

	allSame := true
	for i := 1; i < n; i++ {
		if group[i] != group[0] {
			allSame = false
			break
		}
	}
	if allSame {
		// Duplicating across two paths sharing the exact same bottleneck
		// doubles queue pressure with zero path diversity.
		p.Duplicate = false
	}

	// Compute coupled ceiling: for each equivalence class of >=2 paths
	// experiencing queuing, cap its combined budget near measured delivery
	// while preserving full capacity of any independent (disjoint) paths.
	var seen [maxPaths + 1]bool
	var aggregateCap float64
	cappedAny := false
	for i := range n {
		g := group[i]
		if seen[g] {
			continue
		}
		seen[g] = true
		var members int
		var sumRate, sumDeliv, maxQ float64
		for j := range n {
			if group[j] != g {
				continue
			}
			members++
			sumRate += p.Paths[j].rate()
			sumDeliv += p.Paths[j].Delivery
			maxQ = max(maxQ, p.Paths[j].Queue)
		}
		if members >= 2 && sumDeliv > 0 && maxQ > 5 && sumRate > sumDeliv*1.12 {
			aggregateCap += max(InitialRate, sumDeliv*1.05)
			cappedAny = true
		} else {
			aggregateCap += sumRate
		}
	}
	if cappedAny && aggregateCap > 0 {
		if p.Ceiling == 0 || aggregateCap < p.Ceiling {
			p.Ceiling = aggregateCap
		}
	}
}
