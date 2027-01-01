package direct

import (
	"context"
	"time"

	"losute/pkg/route"
)

type peerEvent struct {
	joined   bool
	name, ip string
}

// Invoke the platform outside the session and directory locks.
func (s *Session) notifyPeers(events []peerEvent) {
	if len(events) == 0 || s.ctx.Err() != nil {
		return
	}
	for _, e := range events {
		s.opts.OnPeerEvent(e.joined, e.name, e.ip)
	}
}

func (s *Session) removePeer(id string, p *peer, events *[]peerEvent) {
	p.cancel()
	delete(s.peers, id)
	if events != nil {
		*events = append(*events, peerEvent{name: p.Name, ip: p.IP})
	}
}

func (s *Session) reconcile(self record, changes map[string]member, full bool) []peerEvent {
	// The first directory is a baseline, not a burst of join notifications.
	var events []peerEvent
	var notify *[]peerEvent
	if s.seat.Slot != 0 && s.opts.OnPeerEvent != nil {
		notify = &events
	}
	s.applyDepartures(changes, notify)
	if !full && len(changes) == 0 && !s.lan.recheck {
		return events
	}
	rebuild := full || s.lan.recheck
	s.lan.recheck = false
	if full {
		s.prune(self, changes, notify)
	}
	var added []*peer
	for id, m := range changes {
		p := s.peers[id]
		if p == nil {
			p = s.addPeer(id, m)
			if notify != nil {
				added = append(added, p)
			}
		} else if p.order != m.order || p.absent {
			p.dirty++
			s.wake.send()
		}
		if p.updateMember(m) {
			rebuild = true
		}
		if len(m.offers) > 0 {
			s.activate(p)
			s.consumeOffers(p, m.offers)
		}
	}
	if !rebuild {
		return events
	}
	for id, p := range s.peers {
		if p.absent && !p.hasTransport() {
			s.removePeer(id, p, notify)
		}
	}
	s.indexRoom(self)
	for _, p := range added {
		events = append(events, peerEvent{joined: true, name: p.Name, ip: p.IP})
	}
	s.connectRoom(self)
	now := time.Now()
	s.refreshPressure(now)
	s.reroute(now)
	return events
}

// updateMember reports whether the virtual address index needs rebuilding.
func (p *peer) updateMember(m member) bool {
	reindex := p.slot != m.slot || p.MAC != m.MAC || p.absent
	p.Name = m.Name
	if !m.card.AvatarSet && p.order == m.order {
		m.card.Avatar, m.card.AvatarSet = p.card.Avatar, p.card.AvatarSet
	} else {
		p.AvatarVersion++
		p.avatar = m.avatar
		p.HasAvatar = len(p.avatar) > 0
	}
	p.card = m.card
	p.absent = false
	p.slot, p.order = m.slot, m.order
	p.MAC = m.MAC
	return reindex
}

// A departure can reach us via another member before the direct goodbye,
// or after a lost lease. Discard queued snapshots and the remaining socket
// in both cases, even when the directory no longer has a record to remove.
func (s *Session) applyDepartures(changes map[string]member, events *[]peerEvent) {
	h := s.book
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for id := range h.gone {
		delete(changes, id)
		if p := s.peers[id]; p != nil {
			s.removePeer(id, p, events)
			s.lan.recheck = true
		}
	}
}

// A missed heartbeat can disable scheduling while the last authenticated
// socket is still recovering. Keep that socket until ICE closes it.
func (p *peer) hasTransport() bool {
	for _, l := range p.paths {
		if l.out != nil {
			return true
		}
	}
	return false
}

// An explicit leave, a reused virtual IP or a full room takes precedence.
func (s *Session) prune(self record, changes map[string]member, events *[]peerEvent) {
	occupied := [256]bool{}
	occupied[self.Slot] = true
	for _, m := range changes {
		occupied[m.slot] = true
	}
	for id, p := range s.peers {
		if _, present := changes[id]; present {
			continue
		}
		if p.ctx.Err() == nil && p.hasTransport() && !occupied[p.slot] {
			p.absent = true
			continue
		}
		s.removePeer(id, p, events)
	}
}

func (s *Session) addPeer(id string, m member) *peer {
	p := &peer{PeerView: PeerView{ID: id, Name: m.Name, OnDemand: true}, pair: m.pair, networks: m.Networks}
	p.ctx, p.cancel = context.WithCancel(s.ctx)
	s.peers[id] = p
	if len(s.peers) == 1 {
		s.recheck.send()
		s.recheck6.send()
	}
	return p
}

func (s *Session) activate(p *peer) {
	if !p.OnDemand {
		return
	}
	p.OnDemand = false
	p.paths = make(map[string]*path, len(s.opts.Networks))
	for _, network := range s.opts.Networks {
		name := network.String()
		l := &path{sample: route.Sample{Name: name}, changed: make(notice, 1), ice: ICEView{Network: name, State: "gathering"}}
		p.paths[name] = l
		if p.networks&transportBit(network) == 0 {
			l.ice.State = "unsupported"
			continue
		}
		s.workers.Go(func() { s.maintain(p, l, network) })
	}
}

func (s *Session) consumeOffers(p *peer, offers map[string]offer) {
	for name, next := range offers {
		l := p.paths[name]
		if l == nil || l.ice.State == "unsupported" || !next.advances(l.remote) {
			continue
		}
		l.remote = next
		if l.stopSetup != nil && next.Generation > l.local.Generation {
			l.stopSetup()
		}
		l.changed.send()
	}
}
