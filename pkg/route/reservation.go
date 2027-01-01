package route

import (
	"strings"
	"time"
)

// Plain data on one uncapped path needs no ranking. After the slot check
// in ScheduleInto we only need to honor that writer's outstanding debt.
func (s *Pacer) singleWriter(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte) ([]Packet, error) {
	i := s.slot(p.Primary, now)
	if i < 0 {
		return nil, ErrBusy
	}
	start := now
	if next := s.paths[i].next; next.After(start) {
		start = next
	}
	if start.After(admission) {
		return nil, ErrBusy
	}
	var packets []Packet
	if batch != nil {
		packets = batch[:p.K]
	} else {
		packets = make([]Packet, p.K)
	}
	tx := time.Duration(float64(p.shardSize(len(data))+FrameOverhead) / p.Paths[0].rate() * float64(time.Second))
	deadline := now.Add(MaxQueue)
	next := start
	for j := range packets {
		send := next
		// For shards of one unmetered datagram, avoid a second timer
		// below a millisecond. The next datagram pays the full time for
		// all shards, even when their send timestamps coincide.
		if tx < time.Millisecond || send.After(admission) {
			send = start
		}
		packets[j] = Packet{Path: p.Primary, At: send, Deadline: deadline}
		next = next.Add(tx)
	}
	if err := p.encode(seq, data, packets); err != nil {
		return nil, err
	}
	// Charge the whole datagram. Only an already elapsed interval can
	// offset that charge, so packet timestamps never precede admission.
	next = next.Add(-s.catchUp(s.paths[i], p, now, tx))
	s.paths[i] = reservation{p.Primary, next}
	s.lastCap, s.global = 0, time.Time{}
	return packets, nil
}

// On a coarse clock the adapter can submit a full batch in one tick.
// Discarding every sub-tick gap makes the next batch wait a second time.
// Keep at most a quarter millisecond or 64 frame times of unused service
// on the same active, uncapped path. Never bank time across an idle gap.
func (s *Pacer) catchUp(prev reservation, p *Plan, now time.Time, tx time.Duration) time.Duration {
	const maxCredit = time.Millisecond / 4
	if tx >= maxCredit || !prev.next.Before(now) || prev.name != p.Primary {
		return 0
	}
	if s.demand == 0 || s.lastCap != 0 || p.Brake || p.Cautious || p.draining {
		return 0
	}
	lag := now.Sub(prev.next)
	if lag >= time.Millisecond {
		return 0
	}
	return min(lag, maxCredit, 64*tx)
}

// A draft reserves queue slots and time on a copy of the pacer. Failed
// admission leaves every transport free for the next datagram.
type draft struct {
	pending                    Pacer
	plan                       Plan
	now, admission, deadline   time.Time
	packets                    []Packet
	slots                      [maxPaths]int
	size, jitterLimit          float64
	spread, preferShort, split bool
	sticky                     string
}

func (s *Pacer) stickyPath(p *Plan, now time.Time) string {
	if p.Flow == 0 || len(p.Paths) < 2 {
		return ""
	}
	fl := s.flows[p.Flow&(flowletSlots-1)]
	if fl.flow != p.Flow || fl.path == "" {
		return ""
	}
	// Hold a flow on its path across gaps smaller than the inter-path
	// arrival skew so packets of one stream arrive in order. Never pin a
	// flow onto a secondary TCP path when a healthier primary exists.
	minRTT, maxRTT, maxJitter := p.Paths[0].RTT, p.Paths[0].RTT, p.Paths[0].Jitter
	found := false
	for i := range p.Paths {
		v := &p.Paths[i]
		minRTT = min(minRTT, v.RTT)
		maxRTT = max(maxRTT, v.RTT)
		maxJitter = max(maxJitter, v.Jitter)
		if v.Name == fl.path && !v.Late && v.Queue < 15 && (!isTCP(v.Name) || v.Name == p.Primary) {
			found = true
		}
	}
	if !found {
		return ""
	}
	gap := time.Duration((max(20, (maxRTT-minRTT)/2+maxJitter)) * float64(time.Millisecond))
	gap = min(80*time.Millisecond, gap)
	if now.Sub(fl.last) >= gap {
		return ""
	}
	return fl.path
}

func (s *Pacer) schedule(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte, slots [maxPaths]int) ([]Packet, error) {
	sticky := s.stickyPath(p, now)
	d := draft{
		pending: *s, plan: *p, slots: slots, now: now, admission: admission, deadline: now.Add(MaxQueue),
		size: float64(p.shardSize(len(data)) + FrameOverhead), jitterLimit: max(18, 1.5*p.Paths[0].Jitter),
		spread:      len(p.Paths) > 1 && p.frames() == 1 && p.Flow == 0,
		split:       p.K > 1 && len(data) > p.Paths[0].ShardLimit(),
		preferShort: p.Cautious && s.demand < .45*p.Paths[0].rate(),
		sticky:      sticky,
	}
	if batch != nil {
		d.packets = batch[:0]
	} else {
		d.packets = make([]Packet, 0, p.frames())
	}
	d.prepare()
	for range p.K {
		if !d.reserve(nil, "", "", false) {
			return nil, ErrBusy
		}
	}
	avoid := ""
	if p.K == 1 && len(p.Paths) > 1 {
		avoid = d.packets[0].Path
	}
	for range p.M {
		if !d.reserve(nil, avoid, "", true) {
			break
		}
	}
	if err := p.encode(seq, data, d.packets); err != nil {
		return nil, err
	}
	if p.Duplicate {
		d.addCopies()
	}
	if p.Flow != 0 && len(d.packets) > 0 {
		d.pending.flows[p.Flow&(flowletSlots-1)] = flowlet{
			flow: p.Flow,
			path: d.packets[0].Path,
			last: now,
		}
	}
	*s = d.pending
	return d.packets, nil
}

func (d *draft) prepare() {
	p, s := &d.plan, &d.pending
	if p.Ceiling == 0 {
		s.global = time.Time{}
	} else if p.Ceiling > s.lastCap && s.global.After(d.now) {
		// A higher allowance repays the outstanding byte debt faster.
		remaining := float64(s.global.Sub(d.now)) * s.lastCap / p.Ceiling
		s.global = d.now.Add(time.Duration(remaining))
	}
	s.lastCap = p.Ceiling
}

func (d *draft) addCopies() {
	p := &d.plan
	other := ""
	if p.K == 1 && p.M > 0 {
		if len(d.packets) < 2 {
			return
		}
		other = d.packets[1].Path
	}
	for _, pkt := range d.packets[:p.K] {
		d.reserve(pkt.Frame, pkt.Path, other, true)
	}
}

type candidate struct {
	path, slot       int
	start, end, send time.Time
	score            float64
}

func (d *draft) reserve(frame []byte, avoid, other string, repair bool) bool {
	p := &d.plan
	best := candidate{path: -1}
	for j := range p.Paths {
		v := &p.Paths[j]
		if v.Name == avoid || v.Name == other || d.slots[j] <= 0 {
			continue
		}
		if option, ok := d.candidate(j, repair); ok && (best.path < 0 || option.score < best.score) {
			best = option
		}
	}
	if best.path < 0 {
		return false
	}
	name := p.Paths[best.path].Name
	d.slots[best.path]--
	d.pending.paths[best.slot] = reservation{name, best.end}
	if p.Ceiling > 0 {
		d.pending.global = best.start.Add(time.Duration(d.size / p.Ceiling * float64(time.Second)))
	}
	d.packets = append(d.packets, Packet{name, frame, best.send, d.deadline})
	return true
}

// Evaluate the path without changing its slot or charging serialization time.
func (d *draft) candidate(j int, repair bool) (candidate, bool) {
	v := &d.plan.Paths[j]
	if d.size > float64(v.ShardLimit()+FrameOverhead) {
		return candidate{}, false
	}
	slot := d.pending.slot(v.Name, d.now)
	if slot < 0 {
		return candidate{}, false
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
	if start.After(d.admission) {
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
	if !repair && d.sticky != "" {
		if v.Name == d.sticky {
			// Keep an active flowlet in order while leaving headroom below
			// MaxQueue so a saturated path can overflow before dropping.
			return score - min(12, max(6, .5*v.Jitter))
		}
		// Avoid spilling an active flowlet onto a TCP secondary unless
		// the sticky path cannot admit the packet in time.
		if tcp {
			score += 32
		}
	}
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
