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

func (p *peer) drainRecovered() (route.Datagram, bool) {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		return route.Datagram{}, false
	}
	return p.decoder.DrainRecovered()
}

func (s *Session) receive(from *peer, frame []byte) {
	s.receiveOwned(from, frame, nil)
}

func (s *Session) receiveOwned(from *peer, frame []byte, owned **rxFrame) {
	packet := from.decode(frame)
	s.deliverDatagram(from, &packet, owned)
	for {
		extra, ok := from.drainRecovered()
		if !ok {
			return
		}
		s.deliverDatagram(from, &extra, nil)
	}
}

func (s *Session) deliverDatagram(from *peer, packet *route.Datagram, owned **rxFrame) {
	defer packet.Release()
	data := packet.Data
	if len(data) < 2 {
		return
	}
	s.mu.Lock()
	now := time.Now()
	from.Recovered += packet.Recovered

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
		packet.Data = data[1:]
		s.injectPacket(src, group, packet, owned)
	}
	s.mu.Unlock()
}
