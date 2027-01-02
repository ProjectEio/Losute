package direct

import (
	"time"

	"losute/pkg/route"
)

const (
	appText    byte = 1
	appSegment byte = 7 // 2–6 are reserved for relay and group envelopes
)

func application(b []byte) bool {
	return len(b) >= 2 && len(b) <= route.MaxPayload && (b[0] == appText || b[0] == appSegment)
}

// Paths to one peer share a reorder window. FEC reconstruction must not
// stall forwarding, probes or other peers.
func (p *peer) decode(frame []byte) route.Datagram {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		p.decoder = new(route.Decoder)
	}
	return p.decoder.Take(frame)
}

func (p *peer) decodeBatch(frame []byte, extras *[8]route.Datagram) (route.Datagram, int) {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		p.decoder = new(route.Decoder)
	}
	first := p.decoder.Take(frame)
	n := 0
	for n < len(extras) {
		extra, ok := p.decoder.DrainRecovered()
		if !ok {
			break
		}
		extras[n] = extra
		n++
	}
	return first, n
}

func (p *peer) drainRecoveredBatch(extras *[8]route.Datagram) int {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		return 0
	}
	n := 0
	for n < len(extras) {
		extra, ok := p.decoder.DrainRecovered()
		if !ok {
			break
		}
		extras[n] = extra
		n++
	}
	return n
}

func (s *Session) receiveOwned(from *peer, frame []byte, owned **rxFrame) {
	s.receiveOwnedAt(from, frame, owned, time.Now())
}

// receiveOwnedAt decodes a primary frame and any simultaneously recovered
// WindowFEC burst frames in a single decodeMu/Session.mu pair on the common path.
func (s *Session) receiveOwnedAt(from *peer, frame []byte, owned **rxFrame, now time.Time) {
	var extras [8]route.Datagram
	packet, n := from.decodeBatch(frame, &extras)
	if len(packet.Data) < 2 && n == 0 {
		packet.Release()
		return
	}
	s.mu.Lock()
	s.deliverDatagramLocked(from, &packet, owned, now)
	for i := range n {
		s.deliverDatagramLocked(from, &extras[i], nil, now)
	}
	s.mu.Unlock()
	if n < len(extras) {
		return
	}
	for {
		n = from.drainRecoveredBatch(&extras)
		if n == 0 {
			return
		}
		s.mu.Lock()
		for i := range n {
			s.deliverDatagramLocked(from, &extras[i], nil, now)
		}
		s.mu.Unlock()
		if n < len(extras) {
			return
		}
	}
}

func (s *Session) deliverDatagramLocked(from *peer, packet *route.Datagram, owned **rxFrame, now time.Time) {
	defer packet.Release()
	data := packet.Data
	if len(data) < 2 {
		return
	}
	from.Recovered += packet.Recovered

	group := data[0] >= groupDirect && data[0] <= groupDelivery
	var src *peer
	if group {
		src, data = s.unpackGroup(from, data, now)
	} else {
		src, data = s.unwrap(from, data, now)
	}
	if src == nil {
		return
	}
	src.Received++
	if data[0] == appText {
		target := s.lan.view.IP
		if group {
			target = ""
		}
		s.addMessage(Message{From: src.Name, FromIP: src.IP, Text: string(data[1:]), Target: target})
	} else if s.lan.device != nil {
		packet.Data = data[1:]
		s.injectPacket(src, group, packet, owned)
	}
}
