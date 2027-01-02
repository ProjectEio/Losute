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
func (p *peer) decodeBatch(frame []byte, batch []route.Datagram) int {
	p.decodeMu.Lock()
	defer p.decodeMu.Unlock()
	if p.decoder == nil {
		p.decoder = new(route.Decoder)
	}
	n := 0
	if frame != nil {
		packet := p.decoder.Take(frame)
		if len(packet.Data) == 0 {
			packet.Release()
		} else {
			batch[0] = packet
			n++
		}
	}
	for n < len(batch) {
		packet, ok := p.decoder.DrainRecovered()
		if !ok {
			break
		}
		batch[n] = packet
		n++
	}
	return n
}

// Only the first packet can borrow the input frame. Keep the lock hold
// bounded even if a single repair completes an entire FEC window.
func (s *Session) receiveOwned(from *peer, frame []byte, owned **rxFrame) {
	var batch [8]route.Datagram
	for {
		n := from.decodeBatch(frame, batch[:])
		if n == 0 {
			return
		}
		s.mu.Lock()
		// Parallel readers can finish decoding in a different order. Sample
		// time after serialization so ingress and relay clocks never rewind.
		now := time.Now()
		for i := range n {
			s.deliverDatagramLocked(from, &batch[i], owned, now)
			owned = nil
		}
		s.mu.Unlock()
		if n < len(batch) {
			return
		}
		frame = nil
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
		if src == from && !group {
			src.acks.observe(data, now)
		}
		packet.Data = data[1:]
		s.injectPacket(src, group, packet, owned)
	}
}
