package direct

import (
	"encoding/binary"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// The sender chooses the entire path. Retries are only possible before
// admission, so a packet accepted by one writer never enters another path
// as a second, independent relay delivery.
func (s *Session) send(dst *peer, data []byte) error {
	if !application(data) {
		return route.ErrFrame
	}
	now := time.Now()
	s.refreshRoutes(now)
	if dst.selected.Via != "" && s.relayVia(dst, dst.selected, data, now) == nil {
		return nil
	}
	err := s.sendDirect(dst, data, false)
	if err == nil {
		dst.Sent++
		return nil
	}
	if dst.backup.Via != "" {
		return s.relayVia(dst, dst.backup, data, now)
	}
	return err
}

const relayContext = "losute/route/v2:"

// Session.mu serializes packet admission. The scheduler copies each shard
// into writer-owned memory before the next call may reuse these buffers.
type relayBuffers struct {
	payload [8 + route.MaxPayload]byte
	packet  [route.MaxPayload + route.RelayOverhead - 3 + maxMembers]byte
	aad     [len(relayContext) + 1 + maxMembers]byte
}

func (r *relayBuffers) context(header []byte) []byte {
	prefix := append(r.aad[:0], relayContext...)
	return append(prefix, header[2:]...)
}

// The only mutable field is the cursor. The source and destination bind
// every slot, including the complete order of volunteers, to the payload.
func (s *Session) relayVia(dst *peer, path forwardingPath, data []byte, now time.Time) error {
	first := s.peers[path.Via]
	if first == nil || !first.advert.current(now) {
		return route.ErrBusy
	}
	dst.relaySeq++
	work := &s.relayFrames
	raw := work.payload[:8+len(data)]
	binary.BigEndian.PutUint64(raw, dst.relaySeq)
	copy(raw[8:], data)
	n := len(path.hops) + 2
	buf := work.packet[:3+n]
	buf[0], buf[1], buf[2], buf[3] = relayEnvelope, 1, byte(n), s.lan.prefix[3]
	copy(buf[4:], path.hops)
	buf[2+n] = dst.slot
	out := dst.pair.Seal(buf, nil, raw, work.context(buf))
	if err := s.sendDirect(first, out, false); err != nil {
		return err
	}
	dst.Sent++
	dst.RelayedSent++
	return nil
}

func (s *Session) unwrap(from *peer, b []byte, now time.Time) (*peer, []byte) {
	if len(b) < 2 || s.peers[from.ID] != from {
		return nil, nil
	}
	if application(b) {
		return from, b
	}
	if b[0] != relayEnvelope || len(b) < route.RelayOverhead+2 {
		return nil, nil
	}
	at, n := int(b[1]), int(b[2])
	if n < 3 || n > maxMembers || at < 1 || at >= n || len(b) < 3+n+8+28+2 || len(b) > 3+n+8+28+route.MaxPayload {
		return nil, nil
	}
	path := b[3 : 3+n]
	if path[at] != s.lan.prefix[3] || path[at-1] != from.slot || !from.advert.current(now) {
		return nil, nil
	}
	var used wire.Slots
	for i, slot := range path {
		if used.Has(slot) || i != at && s.lan.bySlot[slot] == nil {
			return nil, nil
		}
		used.Add(slot)
	}
	if at+1 < n {
		s.forward(from.slot, s.lan.bySlot[path[at+1]], b, now)
		return nil, nil
	}
	origin := s.lan.bySlot[path[0]]
	// The receiver owns the decoded datagram until delivery completes.
	ciphertext := b[3+n:]
	body, err := origin.pair.Open(ciphertext[:0], nil, ciphertext, s.relayFrames.context(b[:3+n]))
	if err != nil || !application(body[8:]) || !origin.seen.accept(binary.BigEndian.Uint64(body)) {
		return nil, nil
	}
	origin.RelayedReceived++
	return origin, body[8:]
}

// A forwarder can only advance one position along an existing direct
// link. It cannot recursively route, choose a different recipient, or
// turn an arriving envelope into an arbitrary network request.
func (s *Session) forward(fromSlot byte, next *peer, b []byte, now time.Time) {
	if !next.advert.current(now) {
		s.forwardDrops++
		return
	}
	b[1]++
	err := s.sendDirect(next, b, true)
	if err != nil {
		s.forwardDrops++
	}
	var nextRate, nextQueue float64
	for i := range next.Plan.Paths {
		nextRate += next.Plan.Paths[i].Rate
		nextQueue = max(nextQueue, next.Plan.Paths[i].Queue)
	}
	s.backpressure.ObserveForward(fromSlot, next.slot, err != nil, nextRate, nextQueue, now)
}
