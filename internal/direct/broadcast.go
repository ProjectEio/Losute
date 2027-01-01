package direct

import (
	"encoding/binary"
	"errors"
	"time"

	"losute/pkg/route"
)

const (
	groupDirect byte = 4 + iota
	groupRequest
	groupDelivery
)

var errStorm = errors.New("广播过于频繁，已抑制")

// Bound broadcast bursts independently of unicast and relayed traffic.
type stormGuard struct {
	last   time.Time
	tokens float64
}

func (g *stormGuard) allow(now time.Time, rate, burst int) bool {
	if g.last.IsZero() {
		g.tokens = float64(burst)
	}
	g.tokens = min(float64(burst), g.tokens+max(0., now.Sub(g.last).Seconds())*float64(rate))
	g.last = now
	if g.tokens < 1 {
		return false
	}
	g.tokens--
	return true
}

func (s *Session) broadcast(data []byte) error {
	if !application(data) {
		return route.ErrFrame
	}
	now := time.Now()
	lan := &s.lan
	if !lan.outgoing.allow(now, 32, 12) {
		lan.view.Suppressed++
		return errStorm
	}
	s.refreshRoutes(now)
	lan.seq++
	self := lan.prefix[3]
	tree := s.planGroup()

	direct := binary.BigEndian.AppendUint64([]byte{groupDirect}, lan.seq)
	direct = append(direct, data...)
	var request []byte
	var sent targets
	for _, p := range s.peers {
		if tree.parent[p.slot] != self {
			continue
		}
		frame := direct
		if tree.branches.has(p.slot) {
			if request == nil {
				request = binary.BigEndian.AppendUint64([]byte{groupRequest, self}, lan.seq)
				request = append(tree.encode(request), data...)
			}
			frame = request
		}
		if s.sendDirect(p, frame, false) != nil {
			continue
		}
		p.Sent++
		sent.add(p.slot)
		lan.view.Copies++
	}
	if sent == (targets{}) {
		return errors.New("暂无可用路径或发送队列已满")
	}
	for _, p := range s.peers {
		if tree.first[p.slot] == p.slot || !tree.recipients.has(p.slot) || !sent.has(tree.first[p.slot]) {
			continue
		}
		p.Sent++
		p.RelayedSent++
		lan.view.Saved++
	}
	lan.view.Broadcasts++
	return nil
}

func (s *Session) unpackGroup(from *peer, frame []byte, now time.Time) (*peer, []byte) {
	if s.peers[from.ID] != from || len(frame) < 11 {
		return nil, nil
	}
	origin := from
	b := frame[1:]
	if frame[0] != groupDirect {
		if frame[0] != groupRequest && frame[0] != groupDelivery {
			return nil, nil
		}
		origin = s.lan.bySlot[b[0]]
		if origin == nil || !from.advert.current(now) {
			return nil, nil
		}
		if origin == from && frame[0] == groupDelivery {
			return nil, nil
		}
		b = b[1:]
	}
	var tree broadcastTree
	payload := b[8:]
	if frame[0] == groupRequest {
		payload = tree.decode(payload, origin.slot, s.lan.prefix[3], from.slot)
	}
	if !application(payload) {
		return nil, nil
	}
	if !origin.broadcastSeen.accept(binary.BigEndian.Uint64(b)) || !origin.ingress.allow(now, 32, 12) || !s.lan.incoming.allow(now, 256, 64) {
		s.lan.view.Suppressed++
		return nil, nil
	}
	if frame[0] == groupRequest {
		s.forwardGroup(&tree, frame, payload, now)
	}
	if origin != from {
		origin.RelayedReceived++
	}
	s.lan.view.Received++
	return origin, payload
}

func (s *Session) forwardGroup(tree *broadcastTree, frame, payload []byte, now time.Time) {
	var leaf []byte
	for slot, parent := range tree.parent {
		if parent != s.lan.prefix[3] {
			continue
		}
		p := s.lan.bySlot[slot]
		branch := tree.branches.has(byte(slot))
		if p == nil || !p.advert.current(now) {
			s.forwardDrops++
			continue
		}
		if !s.lan.forwarding.allow(now, 1024, 512) {
			s.lan.view.Suppressed++
			continue
		}
		out := frame
		if !branch {
			if leaf == nil {
				leaf = append([]byte{groupDelivery}, frame[1:10]...)
				leaf = append(leaf, payload...)
			}
			out = leaf
		}
		if s.sendDirect(p, out, true) != nil {
			s.forwardDrops++
			continue
		}
		s.lan.view.Fanout++
	}
}
