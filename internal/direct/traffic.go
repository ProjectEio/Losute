package direct

import (
	"encoding/binary"
	"errors"
	"time"

	"losute/internal/vnet"
	"losute/pkg/route"
)

// The relay can see the endpoints but not the encrypted inner ports.
// Hash both endpoint bytes so senders sharing a destination spread out.
func flowKey(data []byte) uint32 {
	if len(data) < 6 {
		return 0
	}
	var h uint32
	switch data[0] {
	case relayEnvelope:
		n := int(data[2])
		if n < 3 || n > maxMembers || n > len(data)-3 {
			return 0
		}
		h = 1<<31 | uint32(data[3])<<8 | uint32(data[n+2])
	case appSegment:
		h = uint32(data[1])*2654435761 ^ binary.BigEndian.Uint32(data[2:6])
	default:
		return 0
	}
	h ^= h >> 16
	h *= 0x7feb352d
	h ^= h >> 15
	if h == 0 {
		h = 1
	}
	return h
}

const idleAfter = 6 * interval

// Only active senders contribute pressure. Idle paths may still have old
// measurements from a burst that has already drained.
func (s *Session) refreshPressure(now time.Time) {
	if now.Sub(s.lastPressure) < 20*time.Millisecond {
		return
	}
	s.lastPressure = now
	var pressure route.Pressure
	for _, p := range s.peers {
		if p.Plan.Primary == "" || now.Sub(p.lastSend) >= idleAfter {
			continue
		}
		for _, l := range p.paths {
			pressure.Add(l.updated, l.sample)
		}
	}
	s.guard.Observe(pressure)
}

func (s *Session) choose(p *peer) {
	samples := p.Paths[:0]
	for _, l := range s.peerPaths(p) {
		samples = append(samples, l.sample)
	}
	p.Paths = samples
	old := p.Plan.Primary
	now := time.Now()
	p.sbd.Observe(now, samples)
	p.Plan = p.picker.ChooseAt(samples, true, true, now)
	p.sbd.Apply(&p.Plan)
	s.refreshPressure(now)
	if p.absent && !p.hasTransportExcept(nil) {
		s.lan.recheck = true
		s.wake.send()
	}
	if old != p.Plan.Primary || now.Sub(s.lastRoute) >= routeRefresh {
		s.reroute(now)
	}
	if primary := p.Plan.Primary; primary != "" {
		if p.last != "" && p.last != primary {
			p.Switches++
		}
		p.last = primary
	}
}

func (p *peer) freeSlots(name string) int {
	l := p.paths[name]
	return cap(l.out) - l.queued()
}

func (l *path) queued() int { return len(l.out) + len(l.urgent) }

// The two queues share the original writer budget. Only already charged
// packets can interrupt a pacing sleep, up to one reserved margin.
func (l *path) enqueue(pkt route.Packet) {
	out := l.out
	if pkt.Priority && len(l.urgent) < cap(l.urgent) {
		out = l.urgent
	}
	out <- pkt
}

// Admission and transmission must consult the same writer. An idle
// sibling cannot absorb the next segment of an established TCP flow.
func (p *peer) packetPlan(plan route.Plan, data []byte, now time.Time) (route.Plan, bool) {
	if len(data) > 0 && data[0] == appSegment && vnet.Segment(data[1:]).TCP() {
		if plan.Flow == 0 {
			plan.Flow = flowKey(data)
		}
		return p.pacer.StreamPlan(plan, now), true
	}
	return plan, false
}

func (s *Session) sendDirect(p *peer, data []byte, forwarding bool) error {
	if p.Plan.Primary == "" {
		return errors.New("没有可用的直连路径")
	}
	p.seq++
	now := time.Now()
	// Only this producer can enqueue while Session.mu is held. Consumers
	// can free more slots. Saturated writers are skipped before admission.
	paths := s.guard.Apply(now, p.Plan)
	paths.Flow = flowKey(data)
	plan, _ := p.packetPlan(paths, data, now)
	// After an idle interval, heartbeats alone cannot establish that a
	// payload will pass. Protect the first packet without changing the plan.
	if !forwarding && now.Sub(p.lastSend) >= idleAfter {
		plan.ProtectNext()
	}
	packets, err := p.pacer.ScheduleInto(&s.batch, plan, now, p.seq, data, p.freeSlots)
	if err != nil {
		p.Dropped++
		if errors.Is(err, route.ErrBusy) {
			if lp := p.paths[plan.Primary]; lp != nil {
				lp.busy.Store(true)
			}
		}
		return err
	}
	// Channel demand concerns the peer's whole path set, before narrowing
	// the current stream to its bound writer.
	if !p.parallel && p.demand.Observe(paths, now) {
		s.enableParallel(p)
	}
	p.lastSend = now
	if forwarding {
		s.forwardBytes += int64(route.WireBytes(packets))
		s.forwarded++
	}
	for _, pkt := range packets {
		p.paths[pkt.Path].enqueue(pkt)
	}
	return nil
}
