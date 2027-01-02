package direct

import (
	"time"

	"losute/pkg/route"
)

// Detach before tearing down the socket or negotiating a replacement. The
// room lock serializes admission, so this writer now owns the entire tail.
func (l *livePath) retire(out <-chan route.Packet, pending ...route.Packet) {
	s, p := l.room, l.peer
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.path.out != out {
		return
	}
	urgent := l.path.urgent
	l.path.out, l.path.urgent = nil, nil
	l.path.sample = route.Sample{Name: l.path.sample.Name}
	s.choose(p)
	p.writable.send()
	if p.ctx.Err() != nil {
		return
	}
	now := time.Now()
	for _, pkt := range pending {
		if pkt.Frame != nil {
			p.handoff(pkt, now)
		}
	}
	for len(urgent) > 0 {
		p.handoff(<-urgent, now)
	}
	for len(out) > 0 {
		p.handoff(<-out, now)
	}
}

// A failed write may have reached the peer. Reuse the original datagram
// sequence and shard index so a late copy is delivered at most once.
// The receiving writer applies its own authenticated transport framing.
func (p *peer) handoff(pkt route.Packet, now time.Time) {
	for _, next := range p.Plan.Paths {
		if next.Name == pkt.Path || p.freeSlots(next.Name) == 0 {
			continue
		}
		if moved, ok := p.pacer.Reassign(pkt, next, now); ok {
			p.paths[next.Name].out <- moved
			return
		}
	}
	p.Dropped++
}
