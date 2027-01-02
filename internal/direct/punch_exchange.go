package direct

import (
	"net/netip"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/traversal"
	"losute/pkg/stun"
)

func offerNATMode(o traversal.Offer) NATModeView {
	return NATModeView{Mode: o.Mode.String(), Delta: o.Delta}
}

func localNATMode(view stun.MappingView, o traversal.Offer) NATModeView {
	m := offerNATMode(o)
	if m.Mode == "" || o.Mode == traversal.Variable && o.Delta == 0 {
		m.Pattern = view.Pattern
	}
	return m
}

// A failed measurement can still identify a mapping. Keep that evidence
// in the current view without advertising an unusable endpoint to the peer.
func (s *Session) failedObservation(l *path, gen int, view stun.MappingView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.obsolete(l, gen) {
		return
	}
	partial := traversal.FromObservation(netip.AddrPort{}, view, stun.MappingView{})
	l.ice.Punch = PunchView{Local: localNATMode(view, partial), Error: "stun-error"}
}

// Publish the observation, diagnostics and waiting state together. Only
// evidence from the same network can corroborate a measured port step.
func (s *Session) exchangePunch(p *peer, l *path, gen int, n ice.NetworkType, latest netip.AddrPort, view stun.MappingView) (local, remote traversal.Offer, state string) {
	s.mu.Lock()
	if s.obsolete(l, gen) || l.remote.Generation != gen || p.ctx.Err() != nil {
		s.mu.Unlock()
		return local, remote, "restart"
	}
	prior := s.networkView.UDP4
	waiting, invalid := "punching", "exhausted"
	fast, timeout := 3*time.Second, 4*time.Second
	if n.IsTCP() {
		prior = s.networkView.TCP4
		waiting, invalid = "tcp-waiting", "tcp-no-map"
		fast, timeout = 7*time.Second, 7*time.Second
	}
	local = traversal.FromObservation(latest, view, prior)
	l.ice.Punch = PunchView{Local: localNATMode(view, local)}
	if !local.Valid() {
		l.ice.Punch.Error = "local-invalid"
		s.mu.Unlock()
		return local, remote, invalid
	}
	l.local.Complete, l.local.Punch = true, local
	l.ice.State = waiting
	p.dirty++
	s.fastUntil = time.Now().Add(fast)
	s.wake.send()
	s.mu.Unlock()

	remote, state = s.waitForPunch(p, l, gen, n, timeout)
	return local, remote, state
}

// A notification can belong to a different generation. Recheck under the lock.
func (s *Session) waitForPunch(p *peer, l *path, gen int, n ice.NetworkType, timeout time.Duration) (traversal.Offer, string) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	var none traversal.Offer
	for {
		s.mu.Lock()
		if s.obsolete(l, gen) || l.remote.Generation != gen || p.ctx.Err() != nil {
			s.mu.Unlock()
			return none, "restart"
		}
		remote := l.remote.Punch
		if remote.Valid() {
			if n.IsTCP() {
				if !publicTCP(remote.Endpoint()) || remote.Endpoint() == l.local.Punch.Endpoint() {
					l.ice.Punch.Remote = offerNATMode(remote)
					l.ice.Punch.Error = "peer-invalid"
					s.mu.Unlock()
					return remote, "tcp-no-peer"
				}
				l.ice.State = "tcp-opening"
			}
			s.mu.Unlock()
			return remote, ""
		}
		s.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return none, "closed"
		case <-timer.C:
			s.setPunchError(l, gen, "wait-peer-timeout")
			if n.IsTCP() {
				return none, "tcp-no-peer"
			}
			return none, "exhausted"
		case <-l.changed:
		}
	}
}
