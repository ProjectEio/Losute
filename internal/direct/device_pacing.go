package direct

import (
	"sync"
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

	// Ordered TCP already buffers unacknowledged bytes at the source.
	// Keep one batch on its bound writer and wake after a quarter drains.
	streamPause  = writerBatch
	streamResume = streamPause - streamPause/4
)

// A slow destination may buffer up to one full writer window (absorbing
// video keyframe / TCP bursts without chopping inner TCP cwnd). All queue
// state belongs to Session.mu. Idle destinations own neither a buffer nor a worker.
type deviceQueue struct {
	ring       [writerSlots]*deviceFrame
	head, size int
}

var deviceFrames = sync.Pool{New: func() any { return new(deviceFrame) }}

type deviceFrame struct {
	data    [roomMTU]byte
	n       int
	expires time.Time
}

// Keep the normal adapter path synchronous and copy-free. With a single
// destination, backpressure can reach the device directly. In a larger room
// only the congested destination waits and its packets stay in FIFO order.
func (s *Session) dispatchDevice(d *roomDevice, slot byte, frame []byte) {
	p := s.lan.bySlot[slot]
	if p != nil {
		now := time.Now()
		delay, _ := s.admission(p, frame, now)
		if p.pending != nil || delay > 0 && len(s.peers) > 1 {
			s.deferDevice(d, p, slot, frame, now)
			return
		}
		if delay > 0 && !s.waitForAdmission(d, p, slot, d.ep.IP, frame, now.Add(route.MaxQueue), &d.wait) {
			s.lan.view.AdapterDrops++
			return
		}
	}
	if s.unicast(p, frame) != nil {
		s.lan.view.AdapterDrops++
	}
}

func (s *Session) deferDevice(d *roomDevice, p *peer, slot byte, frame []byte, now time.Time) {
	if len(frame) > roomMTU {
		s.lan.view.AdapterDrops++
		return
	}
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
	pkt := deviceFrames.Get().(*deviceFrame)
	pkt.n = copy(pkt.data[:], frame)
	pkt.expires = now.Add(interval)
	q.ring[(q.head+q.size)%len(q.ring)] = pkt
	q.size++
}

func (s *Session) drainDevice(d *roomDevice, p *peer, slot byte, ip [4]byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := p.pending
	var wait admissionTimer
	for q.size > 0 {
		pkt := q.ring[q.head]
		data := pkt.data[:pkt.n:pkt.n]
		if !s.waitForAdmission(d, p, slot, ip, data, pkt.expires, &wait) || s.unicast(p, data) != nil {
			s.lan.view.AdapterDrops++
		}
		q.ring[q.head] = nil
		deviceFrames.Put(pkt)
		q.head = (q.head + 1) % len(q.ring)
		q.size--
	}
	p.pending = nil
}

// A device reader and each independent drain own their timer. No timer is
// allocated until a packet actually has to wait for serialization or space.
type admissionTimer struct{ timer *time.Timer }

func (w *admissionTimer) wait(delay time.Duration, space notice, done <-chan struct{}) {
	if w.timer == nil {
		w.timer = time.NewTimer(delay)
	} else {
		w.timer.Reset(delay)
	}
	select {
	case <-w.timer.C:
		return
	case <-space:
	case <-done:
	}
	w.timer.Stop()
}

// Never carry a deferred packet across a device or address change. A
// notification is only a hint: the next hop may have changed while waiting.
func (s *Session) waitForAdmission(d *roomDevice, p *peer, slot byte, ip [4]byte, frame []byte, until time.Time, wait *admissionTimer) bool {
	// Wait once for serialization. Competing relay writes must not restart
	// this wait forever: the pacer can reassign work or reject it atomically.
	paced := false
	for s.ctx.Err() == nil && s.lan.device == d && s.lan.bySlot[slot] == p && ip == s.lan.prefix && d.ep.IP == ip {
		now := time.Now()
		if !now.Before(until) {
			return false
		}
		delay, space := s.admission(p, frame, now)
		if delay <= 0 || paced && space == nil {
			return true
		}
		paced = space == nil
		s.mu.Unlock()
		wait.wait(min(delay, until.Sub(now)), space, s.ctx.Done())
		s.mu.Lock()
	}
	return false
}

// Only pause for writer space if all usable transports are busy.
// The downstream pacer still decides which path can send.
func (s *Session) admission(dst *peer, frame []byte, now time.Time) (time.Duration, notice) {
	p := dst
	if dst.selected.Via != "" {
		if hop := s.peers[dst.selected.Via]; hop != nil {
			p = hop
		}
	}
	plan, stream := p.Plan, false
	if p == dst {
		plan, stream = p.packetPlan(plan, frame, now)
	}
	pause := writerPause
	if stream {
		pause = streamPause
	}
	if len(plan.Paths) > 0 && p.writable != nil {
		for i := range plan.Paths {
			if p.paths[plan.Paths[i].Name].queued() < pause {
				return p.pacer.AdmissionDelay(plan, now), nil
			}
		}
		return route.MaxQueue, p.writable
	}
	return p.pacer.AdmissionDelay(plan, now), nil
}
