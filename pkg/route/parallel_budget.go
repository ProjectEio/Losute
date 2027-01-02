package route

import "time"

// Compute the shared pacing budget once per selection. Paths with different
// propagation times must be able to schedule their transmissions independently.
type parallelBudget struct {
	backlogged bool
	drain      float64
}

func measureParallel(paths []Sample) parallelBudget {
	if len(paths) < 2 {
		return parallelBudget{}
	}
	low, high := paths[0].MinRTT, paths[0].MinRTT
	var delivered, queued, debt float64
	var writers int
	for i := range paths {
		v := &paths[i]
		low, high = min(low, v.MinRTT), max(high, v.MinRTT)
		if low <= 0 || high-low > cleanJitterMS {
			return parallelBudget{}
		}
		delivered += v.Delivery
		if v.Delivery > 0 && v.Queue > max(cleanJitterMS, v.Jitter) {
			writers++
			queued += v.Delivery
			debt += v.Delivery * v.Queue
		}
	}
	// Equal propagation times alone do not imply a shared queue. A global
	// clock would otherwise hold an idle writer behind a busy sibling.
	budget := parallelBudget{backlogged: writers > 0}
	// Only multiple backlogged writers carrying a majority of acknowledged
	// bytes can lower the group rate. Repay their measured byte debt over
	// one report interval plus the average excess transit time.
	if writers >= 2 && queued*2 > delivered {
		budget.drain = delivered / (1 + debt/delivered/float64(ReportInterval/time.Millisecond))
	}
	return budget
}

// Leave one packet of sampling error. During startup or an abrupt increase
// in demand let each writer probe independently. Never raise a lower cap.
func (s *Pacer) paceParallel(p *Plan, size int, capacity, spare float64) float64 {
	quantum := float64(size) / MinReportInterval.Seconds()
	limit := s.demand + quantum
	if s.admitted+quantum < s.demand || capacity <= limit {
		return spare
	}
	if p.pacing.drain > 0 {
		limit = min(limit, p.pacing.drain)
	}
	p.Ceiling = limit
	return min(spare, limit)
}
