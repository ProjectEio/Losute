package route

import (
	"strings"
	"time"
)

type candidate struct {
	path, slot       int
	start, end, send time.Time
	score            float64
}

func (d *draft) boundCandidate(avoid, other string, repair bool) candidate {
	if !repair && d.sticky != "" && d.sticky != avoid && d.sticky != other {
		for i := range d.plan.Paths {
			if d.slots[i] > 0 && d.plan.Paths[i].Name == d.sticky {
				if c, ok := d.candidate(i, false); ok {
					return c
				}
				break
			}
		}
	}
	return candidate{path: -1}
}

// A bound writer that can start at the earliest allowed instant cannot
// lose the spill comparison. Skip all other scoring in this common case.
func (d *draft) selectWriter(avoid, other string, repair bool) candidate {
	p := &d.plan
	bound := d.boundCandidate(avoid, other, repair)
	if bound.path >= 0 && (!bound.start.After(d.now) || !bound.start.After(d.pending.global)) {
		return bound
	}
	best := bound
	for j := range p.Paths {
		v := &p.Paths[j]
		if j == bound.path || v.Name == avoid || v.Name == other || d.slots[j] <= 0 {
			continue
		}
		option, ok := d.candidate(j, repair)
		if !ok {
			continue
		}
		if best.path < 0 || option.score < best.score || option.score == best.score && j < best.path {
			best = option
		}
	}
	// Static RTT skew alone cannot move a flow. Use another channel
	// only when its predicted lead exceeds the uncertainty of both
	// arrivals, and the bound writer has real serialization debt.
	if bound.path >= 0 && best.path != bound.path {
		fast, sticky := p.Paths[best.path], p.Paths[bound.path]
		wait := bound.start.Sub(best.start)
		uncertainty := time.Duration((sticky.Jitter + fast.Jitter) * float64(time.Millisecond))
		skew := time.Duration(max(0, fast.RTT-sticky.RTT) * float64(time.Millisecond) / 2)
		if wait <= max(uncertainty+skew, bound.end.Sub(bound.start)) {
			return bound
		}
	}
	return best
}

// Evaluate the path without changing its slot or charging serialization time.
func (d *draft) candidate(j int, repair bool) (candidate, bool) {
	v := &d.plan.Paths[j]
	if d.size > float64(v.ShardLimit()+FrameOverhead) {
		return candidate{}, false
	}
	slot := d.pathSlots[j]
	if slot < 0 || d.pending.paths[slot].name != v.Name {
		slot = d.pending.slot(v.Name, d.now)
		if slot < 0 {
			return candidate{}, false
		}
		if d.pending.paths[slot].name == v.Name {
			d.pathSlots[j] = slot
		}
	}
	next := d.pending.paths[slot].next
	if d.pending.paths[slot].name != v.Name {
		next = time.Time{}
	}
	start := d.now
	if next.After(start) {
		start = next
	}
	if d.pending.global.After(start) {
		start = d.pending.global
	}
	send := start
	if d.mice && !repair && !start.After(d.admission.Add(MaxQueue)) {
		// FQ-CoDel sparse mice fast-lane: emit immediately ahead of
		// bulk pacing debt while still charging the full wire tx time to `end`
		// so aggregate bytes/s stays strictly conserved.
		send = d.now
	} else if start.After(d.admission) {
		// A low-rate path may need the entire deadline for one shard.
		// Admit the rest of the same datagram together, retaining debt.
		if repair || !d.split || len(d.packets) == 0 {
			return candidate{}, false
		}
		send = d.packets[0].At
		if v.Name != d.packets[0].Path && next.After(send) {
			send = next
		}
		if send.After(d.admission) {
			return candidate{}, false
		}
	}
	wait := start.Sub(d.now)
	if repair && !d.plan.canRepair(v, wait, isTCP(v.Name)) {
		return candidate{}, false
	}
	tx := time.Duration(d.size / v.rate() * float64(time.Second))
	return candidate{
		path: j, slot: slot, start: start, end: start.Add(tx), send: send,
		score: d.cost(v, wait, tx, next, repair),
	}, true
}

func isTCP(name string) bool { return strings.HasPrefix(name, "tcp") }

// A volatile TCP stream can hold a repair behind a retransmission.
func (p *Plan) canRepair(v *Sample, wait time.Duration, tcp bool) bool {
	if v.Queue > 20 || wait > 22*time.Millisecond {
		return false
	}
	volatile := v.Jitter > 20 && v.Jitter > 1.6*p.Paths[0].Jitter
	return !volatile || p.Duplicate || !tcp
}

func (d *draft) cost(v *Sample, wait, tx time.Duration, next time.Time, repair bool) float64 {
	tcp := isTCP(v.Name)
	// ECF earliest-arrival component: wait + serialization + one-way propagation.
	arrival := float64(wait+tx)/1e6 + .5*v.RTT
	score := arrival + 1.3*v.Jitter + v.Queue + v.Loss*110
	score += 4 * max(0, v.Jitter-d.jitterLimit)
	if d.spread && (d.pending.demand > v.rate()*.35 || d.pending.demand == 0) {
		// Under load prefer an idle alternative without a fixed rate cap.
		slack := min(26*time.Millisecond, 4*tx)
		score += 1.5 * float64(max(0, next.Sub(d.now)+slack)) / 1e6
	}
	if d.preferShort {
		score += .6 * v.RTT
		if tcp {
			score += min(90, 3*v.Jitter+250*v.Loss)
		}
	}
	// Retransmissions can stall all later packets in the same TCP
	// stream. Also account for volatile paths well above their floor.
	if tcp && v.Jitter > 8 {
		score += min(50, 1.2*v.Jitter+80*v.Loss)
	}
	if v.MinRTT > 0 && v.Jitter > 12 && v.RTT-v.MinRTT > v.Jitter {
		score += .7 * (v.RTT - v.MinRTT)
	}
	if v.Name == d.plan.Primary {
		return score
	}
	if tcp {
		score += 8
	}
	if repair {
		score -= 10
	}
	return score + 1
}
