package direct

import (
	"bytes"
	"time"

	"losute/pkg/route"
)

// Reserve a margin for handoffs and resume a batch before the writer
// empties. Both thresholds are numbers of frames, independent of bitrate.
const (
	writerSlots  = 128
	writerMargin = writerSlots / 8
	writerBatch  = writerSlots / 4
	writerPause  = writerSlots - writerMargin
	writerResume = writerPause - writerBatch
)

// A slow destination may borrow one refill batch. All queue state belongs
// to Session.mu. Idle destinations own neither a buffer nor a worker.
type deviceQueue struct {
	ring       [writerBatch]deviceFrame
	head, size int
}

type deviceFrame struct {
	data    []byte
	expires time.Time
}

// Keep the normal adapter path synchronous and copy-free. With a single
// destination, backpressure can reach the device directly. In a larger room
// only the congested destination waits and its packets stay in FIFO order.
func (s *Session) dispatchDevice(d *roomDevice, slot byte, frame []byte) {
	p := s.lan.bySlot[slot]
	if p != nil {
		now := time.Now()
		delay, _ := s.admission(p, now)
		if p.pending != nil || delay > 0 && len(s.peers) > 1 {
			s.deferDevice(d, p, slot, frame, now)
			return
		}
		if delay > 0 && !s.waitForAdmission(d, p, slot, d.ep.IP, now.Add(route.MaxQueue)) {
			s.lan.view.AdapterDrops++
			return
		}
	}
	if s.unicast(p, frame) != nil {
		s.lan.view.AdapterDrops++
	}
}

func (s *Session) deferDevice(d *roomDevice, p *peer, slot byte, frame []byte, now time.Time) {
	q := p.pending
	if q == nil {
		q = new(deviceQueue)
		p.pending = q
		ip := d.ep.IP
		s.workers.Go(func() { s.drainDevice(d, p, slot, ip) })
	}
	if q.size == len(q.ring) {
		s.lan.view.AdapterDrops++
		return
	}
	// Limit the whole adapter backlog to one feedback period. MaxQueue
	// still bounds the pacer's reservations after each admission.
	q.ring[(q.head+q.size)%len(q.ring)] = deviceFrame{bytes.Clone(frame), now.Add(interval)}
	q.size++
}

func (s *Session) drainDevice(d *roomDevice, p *peer, slot byte, ip [4]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := p.pending
	for q.size > 0 {
		pkt := q.ring[q.head]
		if !s.waitForAdmission(d, p, slot, ip, pkt.expires) || s.unicast(p, pkt.data) != nil {
			s.lan.view.AdapterDrops++
		}
		q.ring[q.head] = deviceFrame{}
		q.head = (q.head + 1) % len(q.ring)
		q.size--
	}
	p.pending = nil
}

// Never carry a deferred packet across a device or address change. A
// notification is only a hint: the next hop may have changed while waiting.
func (s *Session) waitForAdmission(d *roomDevice, p *peer, slot byte, ip [4]byte, until time.Time) bool {
	// Wait once for serialization. Competing relay writes must not restart
	// this wait forever: the pacer can reassign work or reject it atomically.
	paced := false
	for s.ctx.Err() == nil && s.lan.device == d && s.lan.bySlot[slot] == p && ip == s.lan.prefix && d.ep.IP == ip {
		now := time.Now()
		if !now.Before(until) {
			return false
		}
		delay, space := s.admission(p, now)
		if delay <= 0 || paced && space == nil {
			return true
		}
		paced = space == nil
		s.mu.Unlock()
		select {
		case <-s.ctx.Done():
		case <-space:
		case <-time.After(min(delay, until.Sub(now))):
		}
		s.mu.Lock()
	}
	return false
}

// Only pause for writer space if all usable transports are busy.
// The downstream pacer still decides which path can send.
func (s *Session) admission(dst *peer, now time.Time) (time.Duration, notice) {
	p := dst
	if dst.selected.Via != "" {
		if hop := s.peers[dst.selected.Via]; hop != nil {
			p = hop
		}
	}
	if len(p.Plan.Paths) > 0 && p.writable != nil {
		for i := range p.Plan.Paths {
			out := p.paths[p.Plan.Paths[i].Name].out
			if len(out) < writerPause {
				return p.pacer.AdmissionDelay(p.Plan, now), nil
			}
		}
		return route.MaxQueue, p.writable
	}
	return p.pacer.AdmissionDelay(p.Plan, now), nil
}
