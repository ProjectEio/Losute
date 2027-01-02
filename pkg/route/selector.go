package route

import (
	"math"
	"slices"
	"time"
)

type Selector struct {
	current    string
	live, late []Sample
	challenger string
	since      time.Time
}

// Choose reuses its working set. The returned Plan.Paths is valid until
// the next call. Snapshot consumers must take a copy.
func (s *Selector) Choose(samples []Sample, multi, auto bool) Plan {
	return s.ChooseAt(samples, multi, auto, time.Time{})
}

// ChooseAt filters brief score inversions on live links. Zero time keeps
// the instantaneous ranking used by callers without a sampling clock.
func (s *Selector) ChooseAt(samples []Sample, multi, auto bool, now time.Time) Plan {
	live := s.rank(samples)
	if !s.hold(live, now) {
		s.challenger = ""
	}
	if len(live) == 0 {
		s.current = ""
		return Plan{}
	}
	s.current = live[0].Name
	p := Plan{Primary: s.current, K: 1, Paths: live[:1]}
	if multi {
		p.late = s.late[:0]
		p.addAlternates(live[1:])
		s.late = p.late
		p.pacing = measureParallel(p.Paths)
	}
	if auto {
		p.protect()
		// Temporary duplication must not replace active FEC or bypass a brake.
		main := p.Paths[0]
		quiet := main.Queue < 8 && main.Loss < .025 && main.Jitter <= 10
		atRisk := main.Late || main.unconfirmed && quiet
		if atRisk {
			p.ProtectNext()
		}
	}
	return p
}

// Keep a healthy writer through two feedback intervals of noisy measurements.
// Never defer failover, recovery from congestion or a large latency saving.
func (s *Selector) hold(live []Sample, now time.Time) bool {
	if now.IsZero() || len(live) < 2 || live[0].Name == s.current {
		return false
	}
	best := live[0]
	for i := 1; i < len(live); i++ {
		old := live[i]
		if old.Name != s.current {
			continue
		}
		if !best.Late {
			if old.needsHandoff(best) {
				return false
			}
			if s.challenger != best.Name || now.Before(s.since) {
				s.challenger, s.since = best.Name, now
			}
			// Allow at least two ordinary reports and a full response
			// window on the slower path before acting on a marginal gain.
			confirm := confirmationTime(old, best)
			if now.Sub(s.since) >= confirm {
				return false
			}
		} else {
			if old.Late {
				return false
			}
			s.challenger = ""
		}
		copy(live[1:i+1], live[:i])
		live[0] = old
		return true
	}
	return false
}

func confirmationTime(old, best Sample) time.Duration {
	return max(2*ReportInterval, old.ResponseBudget(), best.ResponseBudget())
}

func (v Sample) needsHandoff(best Sample) bool {
	// A whole queue budget saved in propagation or jitter is worth an
	// immediate handoff. Use the existing congestion and loss signals.
	excess := max(v.RTT-best.RTT, v.Jitter-best.Jitter)
	return v.Late || v.tailDrop || v.unconfirmed || v.Burst > 1 ||
		v.Loss >= .05 || v.Queue >= 10 || excess >= float64(MaxQueue.Milliseconds())
}

// Ignore jitter that affects all paths equally. Rank only healthy links
// and stay on the current one when the improvement is within measurement noise.
func (s *Selector) rank(samples []Sample) []Sample {
	live := slices.Grow(s.live[:0], len(samples))
	jitterFloor := math.Inf(1)
	for _, v := range samples {
		if !v.Up || v.Stalled {
			continue
		}
		live = append(live, v)
		if v.Loss < .35 && v.Queue < 24 {
			jitterFloor = min(jitterFloor, v.Jitter)
		}
	}
	s.live = live
	if len(live) < 2 {
		return live
	}
	jitterFloor = max(18, 1.5*jitterFloor)
	// Score each active channel only once. Stable insertion keeps
	// equally good links in their configured order.
	var scratch [maxPaths]float64
	costs := slices.Grow(scratch[:0], len(live))
	for i := range live {
		cost := live[i].cost(jitterFloor)
		j := i
		for j > 0 && costs[j-1] > cost {
			j--
		}
		costs = slices.Insert(costs, j, cost)
		if i != j {
			v := live[i]
			copy(live[j+1:i+1], live[j:i])
			live[j] = v
		}
	}
	threshold := costs[0] + max(10, costs[0]*.17)
	for i := 1; i < len(live) && costs[i] <= threshold; i++ {
		if live[i].Name == s.current {
			v := live[i]
			copy(live[1:i+1], live[:i])
			live[0] = v
			break
		}
	}
	return live
}

func (p *Plan) addAlternates(rest []Sample) {
	rtt := p.Paths[0].RTT
	limit := max(2*rtt, rtt+float64(ReportInterval/time.Millisecond))
	for _, v := range rest {
		if v.Late {
			if v.Delivery > 0 && !v.tailDrop && !v.unconfirmed {
				p.late = append(p.late, v)
			}
			continue
		}
		if v.Loss <= .7 && (v.RTT <= limit || p.Paths[0].Late && len(p.Paths) == 1) {
			p.Paths = append(p.Paths, v)
		}
	}
	if len(p.Paths) > 1 {
		p.Secondary = p.Paths[1].Name
	}
}
