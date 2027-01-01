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
func (p *peer) decode(frame []byte) ([]byte, int) {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		p.decoder = new(route.Decoder)
	}
	return p.decoder.Push(frame)
}

func (s *Session) receive(from *peer, frame []byte) {
	data, recovered := from.decode(frame)
	if len(data) < 2 {
		return
	}
	s.mu.Lock()
	now := time.Now()
	from.Recovered += recovered

	group := data[0] >= groupDirect && data[0] <= groupDelivery
	var src *peer
	if group {
		src, data = s.unpackGroup(from, data, now)
	} else {
		src, data = s.unwrap(from, data, now)
	}
	if src == nil {
		s.mu.Unlock()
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
		s.injectPacket(src, group, data)
	}
	s.mu.Unlock()
}
