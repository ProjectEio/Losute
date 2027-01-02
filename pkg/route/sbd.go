package route

import (
	"time"

	"losute/pkg/route/internal/bottleneck"
)

type sbdTrack struct {
	name   string
	signal bottleneck.Series
}

// SharedBottleneck implements lightweight RFC 8382-style Shared Bottleneck
// Detection (SBD) across a peer's concurrent transports by correlating
// one-way queue/RTT variations. When two paths traverse the same physical
// radio or ISP uplink, SBD couples their aggregate rate ceiling and suppresses
// counter-productive cross-path duplication onto the same bottleneck.
type SharedBottleneck struct {
	tracks  [maxPaths]sbdTrack
	pairs   [maxPaths * (maxPaths - 1) / 2]bottleneck.Pair
	nTracks int
}

func (s *SharedBottleneck) index(name string) int {
	for i := range s.nTracks {
		if s.tracks[i].name == name {
			return i
		}
	}
	return -1
}

func (s *SharedBottleneck) slot(name string) int {
	if i := s.index(name); i >= 0 {
		return i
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
		if s.tracks[i].signal.Last().Before(s.tracks[oldest].signal.Last()) {
			oldest = i
		}
	}
	s.tracks[oldest] = sbdTrack{name: name}
	for k := range maxPaths {
		if k != oldest {
			*s.pair(oldest, k) = bottleneck.Pair{}
		}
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
		sig := v.Queue
		if v.MinRTT > 0 {
			sig = max(sig, max(0, v.RTT-v.MinRTT))
		}
		if t.signal.Observe(now, sig, MinReportInterval/2) {
			updated[i] = true
		}
	}

	for i := range s.nTracks {
		for j := i + 1; j < s.nTracks; j++ {
			if updated[i] || updated[j] {
				s.pair(i, j).Observe(now, &s.tracks[i].signal, &s.tracks[j].signal)
			}
		}
	}
}

// Each unordered pair occupies one slot below the diagonal.
// A path cannot share its bottleneck with itself.
func (s *SharedBottleneck) pair(i, j int) *bottleneck.Pair {
	if i < j {
		i, j = j, i
	}
	return &s.pairs[i*(i-1)/2+j]
}

func (s *SharedBottleneck) coupled(i, j int) bool {
	return i >= 0 && j >= 0 && i != j && s.pair(i, j).Coupled()
}

// Coupled reports whether two named paths are currently classified as sharing
// one physical bottleneck.
func (s *SharedBottleneck) Coupled(a, b string) bool {
	if a == "" || b == "" || a == b {
		return false
	}
	ia, ib := s.index(a), s.index(b)
	return s.coupled(ia, ib)
}

// Apply annotates Plan.SharedGroup, suppresses cross-path duplication when all
// plan paths share one physical bottleneck, and applies a coupled aggregate
// ceiling when a coupled group's combined pacing rate overshoots delivery.
func (s *SharedBottleneck) Apply(p *Plan) {
	n := len(p.Paths)
	if n == 0 {
		return
	}
	group := s.groups(p.Paths)
	p.SharedGroup = group
	if n < 2 {
		return
	}
	if allSameGroup(group[:n]) {
		p.Duplicate = false
	}
	// Compute coupled ceiling in one O(n) pass: for each equivalence class of
	// >=2 paths experiencing queuing, cap its combined budget near measured
	// delivery while preserving full capacity of any independent (disjoint) paths.
	var members [maxPaths + 1]int
	var sumRate, sumDeliv, maxQ [maxPaths + 1]float64
	for i := range n {
		g := group[i]
		members[g]++
		sumRate[g] += p.Paths[i].rate()
		sumDeliv[g] += p.Paths[i].Delivery
		maxQ[g] = max(maxQ[g], p.Paths[i].Queue)
	}
	var aggregateCap float64
	cappedAny := false
	for g := uint8(1); int(g) <= n; g++ {
		if members[g] == 0 {
			continue
		}
		if members[g] >= 2 && sumDeliv[g] > 0 && maxQ[g] > 5 && sumRate[g] > sumDeliv[g]*1.12 {
			aggregateCap += max(InitialRate, sumDeliv[g]*1.05)
			cappedAny = true
		} else {
			aggregateCap += sumRate[g]
		}
	}
	if cappedAny && aggregateCap > 0 {
		if p.Ceiling == 0 || aggregateCap < p.Ceiling {
			p.Ceiling = aggregateCap
		}
	}
}

func allSameGroup(group []uint8) bool {
	for _, id := range group[1:] {
		if id != group[0] {
			return false
		}
	}
	return true
}

func (s *SharedBottleneck) groups(paths []Sample) (group [maxPaths]uint8) {
	// Resolve names once per plan. Each successful merge reduces the
	// number of components, bounding the whole grouping pass by O(n²).
	var tracks [maxPaths]int
	for i := range paths {
		group[i] = uint8(i + 1)
		if i < s.nTracks && s.tracks[i].name == paths[i].Name {
			tracks[i] = i
		} else {
			tracks[i] = s.index(paths[i].Name)
		}
		if tracks[i] < 0 {
			continue
		}
		for j := range i {
			if group[i] == group[j] || tracks[j] < 0 || !s.coupled(tracks[i], tracks[j]) {
				continue
			}
			old := group[i]
			for k := range i + 1 {
				if group[k] == old {
					group[k] = group[j]
				}
			}
		}
	}
	return group
}
