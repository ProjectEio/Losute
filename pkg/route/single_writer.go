package route

import "time"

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
	// A second rate loop starves a TCP sender of ACKs after a brief
	// stall. Native flow control already limits in-flight data. Keep
	// explicit peer caps and use normal pacing for a draining uplink.
	if p.stream && !p.Paths[0].limited && !p.draining {
		tx = 0
	}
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
	if tx == 0 || tx >= maxCredit || !prev.next.Before(now) || prev.name != p.Primary {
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
