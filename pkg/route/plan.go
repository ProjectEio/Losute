// Package route is shared by the simulator and live ICE sessions.
package route

import (
	"math"
	"slices"
	"time"

	"losute/pkg/fec"
)

// Sample describes an end-to-end direct path, never a route via another member.
type Sample struct {
	unconfirmed           bool // recent writes have no matching receiver delivery yet
	tailDrop              bool // loss above probe baseline with rising transit time
	Late                  bool `json:"-"` // awaiting a heartbeat beyond the measured RTT and jitter
	Stalled               bool // probes work but data is not arriving
	Name                  string
	ShardBytes            int `json:",omitempty"` // usable data per frame on this direction
	Up                    bool
	RTT, Jitter, Loss     float64 // milliseconds; Loss is a fraction
	MinRTT                float64 `json:"-"`
	Burst                 int     `json:"-"`
	Rate, Delivery, Queue float64 // paced and acknowledged bytes/s, excess delay in ms
	Reordered             int
}

// ResponseBudget is the ordinary round trip plus the variation already
// allowed by the heartbeat. It is not a path failure timeout.
func (v Sample) ResponseBudget() time.Duration {
	return time.Duration((v.RTT + 4*v.Jitter) * float64(time.Millisecond))
}

func (v *Sample) cost(jitterFloor float64) float64 {
	score := v.RTT + 2*v.Jitter + 300*v.Loss + 3*v.Queue + 5*max(0, v.Jitter-jitterFloor)
	if isTCP(v.Name) {
		score += 32
	} // account for head-of-line blocking
	return score
}

type Plan struct {
	Primary, Secondary string
	K, M               int
	Duplicate          bool
	WindowFEC          bool            `json:"-"` // use systematic cross-packet GF(2^8) sliding-window FEC when packet fits MTU
	Brake              bool            `json:"-"`
	draining           bool            // two low-jitter writers observe excess delay
	Cautious           bool            // reduce repair frequency during RTT inflation
	Paths              []Sample        `json:"-"`
	SharedGroup        [maxPaths]uint8 `json:"-"` // non-zero equal group IDs share a physical bottleneck (RFC 8382 SBD)
	Ceiling            float64         `json:"-"` // aggregate peer budget, bytes/s
	Flow               uint32          `json:"-"` // optional 5-tuple flow hash for in-order affinity
}

// SameBottleneck reports whether two paths in the plan were detected as
// traversing the same physical bottleneck.
func (p Plan) SameBottleneck(i, j int) bool {
	return i >= 0 && j >= 0 && i < maxPaths && j < maxPaths &&
		p.SharedGroup[i] != 0 && p.SharedGroup[i] == p.SharedGroup[j]
}

type Selector struct {
	current    string
	live       []Sample
	challenger string
	since      time.Time
}

func (p *Plan) dropRedundancy() {
	p.K, p.M, p.Duplicate, p.WindowFEC = 1, 0, false, false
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
		p.addAlternates(live[1:])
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
			confirm := max(2*ReportInterval, old.ResponseBudget(), best.ResponseBudget())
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

func (v Sample) needsHandoff(best Sample) bool {
	// A whole queue budget saved in propagation or jitter is worth an
	// immediate handoff. Use the existing congestion and loss signals.
	excess := max(v.RTT-best.RTT, v.Jitter-best.Jitter)
	return v.Late || v.tailDrop || v.unconfirmed || v.Burst > 1 ||
		v.Loss >= .05 || v.Queue >= 10 || excess >= float64(MaxQueue.Milliseconds())
}

// ProtectNext races a single datagram over the standby. The writer still
// enforces its queue deadline and the shared uplink budget.
func (p *Plan) ProtectNext() {
	if p.Secondary != "" && p.M == 0 && !p.Brake && !p.Cautious && !p.draining {
		p.Duplicate = true
	}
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
	// Score each of the four transports only once. Stable insertion keeps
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

func (p *Plan) protect() {
	main := p.Paths[0]
	if isTCP(main.Name) {
		// Racing a second transport can mask TCP head-of-line blocking.
		p.Duplicate = len(p.Paths) > 1 && main.Queue < 20 &&
			(main.Loss > .005 || main.Jitter > 5 || main.Queue > 8 || p.Paths[1].Jitter > 8)
		return
	}
	if main.Queue > 24 || main.Rate > 0 && main.Rate < 16000 && main.Jitter < 9 {
		p.Brake = true
		return
	}
	loss, burst := main.Loss, main.Burst
	if len(p.Paths) > 1 && !isTCP(p.Secondary) {
		loss = .8*loss + .2*p.Paths[1].Loss
		burst = max(burst, p.Paths[1].Burst)
	}
	d := fec.Decide(fec.LinkStats{
		LossRate: loss, MaxBurstLoss: burst, AvailablePaths: len(p.Paths),
		CurrentRTTMs: main.RTT, MinRTTMs: main.MinRTT, JitterMs: main.Jitter,
	})
	if d.CongestionBraked && main.Queue > 10 {
		p.Brake = true
		return
	}
	if d.ParityShards > 0 {
		p.K, p.M, p.Duplicate = d.DataShards, d.ParityShards, d.DuplicateAcrossMP
		if loss < .10 && burst < 3 {
			p.K, p.M = 2, min(2, p.M)
		}
		if main.Queue < 8 {
			p.WindowFEC = true
		}
	}
	// The earliest copy wins when stripe delays diverge. Cross-packet WindowFEC
	// keeps every datagram intact on its own path, so low-loss RTT skew does not
	// need to fall back to 100% per-packet duplication.
	if p.raceShards(loss) && (!p.WindowFEC || loss >= .04 || burst >= 2 || main.Jitter > 10) {
		p.K, p.M, p.WindowFEC = 1, 1, false
		p.Duplicate = len(p.Paths) >= 3 && main.Jitter > 12 && loss >= .08 && p.Paths[2].Queue < 10
	}
}

func (p Plan) raceShards(loss float64) bool {
	if len(p.Paths) < 2 {
		return false
	}
	a, b := p.Paths[0], p.Paths[1]
	if loss == 0 && a.Jitter <= 6 && b.Jitter <= 10 {
		return false
	}
	return p.M > 1 || p.Duplicate || a.Jitter > 6 || b.Jitter > 8 ||
		b.RTT > a.RTT+22 || a.RTT > a.MinRTT+12 || b.Queue > 15
}
