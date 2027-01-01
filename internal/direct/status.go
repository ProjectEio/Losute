package direct

import (
	"time"

	"losute/pkg/route"
)

func (s *Session) Status() Status {
	s.mu.Lock()
	now := time.Now()
	s.refreshRoutes(now)
	v := Status{
		Network: s.networkView, LAN: s.lan.view,
		ID: s.id, Name: s.opts.Name, Access: s.opts.Access,
		PublicSignal: s.publicSignal, InviteError: s.inviteError,
		Provider: string(s.invite.provider), Warning: s.warning,
		UplinkGuard: s.guard.Active(now),
		Forwarded:   s.forwarded, ForwardDrops: s.forwardDrops, ForwardBytes: s.forwardBytes,
		Messages: append([]Message{}, s.messages...),
		Peers:    make([]PeerView, 0, len(s.peers)),
	}
	if s.publicSignal == "http-error" {
		v.SignalHTTP = s.signalHTTP
	}
	if d := s.lan.device; d != nil && d.mapper != nil {
		v.ActiveServices = d.mapper.Active()
		v.Shares = d.mapper.Shares()
		if len(v.Shares) > 0 {
			for _, subnet := range s.localNetworks() {
				v.LocalIPs = append(v.LocalIPs, subnet.Addr().String())
			}
		}
	}
	// The switch index already gives a stable numeric IP order.
	space := s.viewSpace()
	for _, p := range &s.lan.bySlot {
		if p != nil {
			v.Peers = append(v.Peers, s.peerView(p, now, &space))
		}
	}
	if s.inviteCtx != nil {
		if s.inviteCtx.Err() == nil {
			v.Code = s.invite.code()
			if !s.inviteExpires.IsZero() {
				v.InviteExpiresAt = s.inviteExpires.UnixMilli()
			}
		} else {
			v.PublicSignal, v.SignalHTTP = "", 0
		}
	}
	s.mu.Unlock()
	return v
}

// Use one allocation per element type for the entire snapshot. Each
// member owns a non-overlapping slice with no spare capacity. A reader
// can append to it without overwriting another member's data.
type viewSpace struct {
	samples []route.Sample
	ice     []ICEView
	hops    []HopView
}

func (s *Session) viewSpace() viewSpace {
	samples, checks, hops := 0, 0, 0
	for _, p := range &s.lan.bySlot {
		if p == nil {
			continue
		}
		samples += len(p.Paths)
		checks += len(p.paths)
		hops += p.selected.length() + p.backup.length()
	}
	return viewSpace{
		samples: make([]route.Sample, samples),
		ice:     make([]ICEView, checks),
		hops:    make([]HopView, hops),
	}
}

func takeViews[T any](storage *[]T, n int) []T {
	part := (*storage)[:n:n]
	*storage = (*storage)[n:]
	return part
}

func (path forwardingPath) length() int {
	if path.Via == "" {
		return 0
	}
	return len(path.hops) + 1
}

func (s *Session) peerView(p *peer, now time.Time, space *viewSpace) PeerView {
	view := p.PeerView
	view.Hops = s.hopViews(p, p.selected, space)
	view.Backup = s.hopViews(p, p.backup, space)
	view.Paths = takeViews(&space.samples, len(p.Paths))
	copy(view.Paths, p.Paths)
	view.Plan = s.guard.Apply(now, p.Plan)
	view.Plan.Paths = nil // The selector owns this scratch slice. Paths above is the public snapshot.
	view.ICE = takeViews(&space.ice, len(p.paths))[:0]
	for _, n := range s.opts.Networks {
		l := p.paths[n.String()]
		if l == nil {
			continue
		}
		iv := l.ice
		if l.out != nil {
			iv.ShardBytes = l.sample.ShardLimit()
		}
		iv.Local = len(l.local.Candidates)
		iv.Complete = l.local.Complete
		if n.String() == "tcp4" {
			if l.local.Punch.Valid() {
				iv.Local++
			}
			if l.remote.Generation == l.local.Generation && l.remote.Punch.Valid() {
				iv.Remote++
			}
			if now.Sub(l.tcpObserved) < tcpObservationTTL {
				iv.TCPMapping = l.tcpMapping
			}
		}
		view.ICE = append(view.ICE, iv)
	}
	return view
}

// PeerAvatar returns a read-only snapshot, separate from recurring status updates.
func (s *Session) PeerAvatar(id string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == "self" {
		return s.opts.Avatar
	}
	if p := s.peers[id]; p != nil {
		return p.avatar
	}
	return nil
}

// Read only the selected edges from the first hop's advertised tree.
func (s *Session) hopViews(dst *peer, path forwardingPath, space *viewSpace) []HopView {
	if path.Via == "" {
		return []HopView{}
	}
	first := s.peers[path.Via]
	if first == nil || len(first.Plan.Paths) == 0 || first.advert.tree == nil {
		return []HopView{}
	}
	hops := takeViews(&space.hops, path.length())
	hops[0] = HopView{first.ID, first.Plan.Primary, first.Plan.Paths[0].RTT}
	for i := 1; i < len(hops); i++ {
		next := dst
		if i < len(path.hops) {
			next = s.lan.bySlot[path.hops[i]]
		}
		if next == nil {
			return []HopView{}
		}
		edge := first.advert.tree[next.slot]
		hops[i] = HopView{next.ID, edge.Network.String(), edge.RTT}
	}
	return hops
}
