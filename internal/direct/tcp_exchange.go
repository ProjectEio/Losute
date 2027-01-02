package direct

import (
	"net/netip"
	"time"

	"losute/internal/traversal"
)

// Punch is carried inside the existing authenticated, per-pair offer. On
// tcp4 it carries the observed public endpoint plus optional NAT mode/delta
// so peers can pick Cone, Birthday, or Sequential-Diagonal TCP traversal.
func (s *Session) exchangeTCP4(p *peer, l *path, gen int, local traversal.Offer) (traversal.Offer, string) {
	var none traversal.Offer
	localEP := netip.AddrPortFrom(local.Addr, local.Port)
	s.mu.Lock()
	if s.obsolete(l, gen) || l.remote.Generation != gen || p.ctx.Err() != nil {
		s.mu.Unlock()
		return none, "restart"
	}
	if !local.Valid() {
		l.ice.PunchError = "local-invalid"
		s.mu.Unlock()
		return none, "tcp-no-map"
	}
	l.ice.LocalMode, l.ice.LocalDelta = local.Mode.String(), local.Delta
	l.local.Punch = local
	l.ice.State = "tcp-waiting"
	p.dirty++
	s.fastUntil = time.Now().Add(7 * time.Second)
	s.wake.send()
	s.mu.Unlock()

	timer := time.NewTimer(7 * time.Second)
	defer timer.Stop()
	for {
		s.mu.Lock()
		if l.remote.Generation != gen || s.obsolete(l, gen) || p.ctx.Err() != nil {
			s.mu.Unlock()
			return none, "restart"
		}
		remote := l.remote.Punch
		if remote.Valid() {
			ep := netip.AddrPortFrom(remote.Addr, remote.Port)
			if !publicTCP(ep) || ep == localEP {
				s.mu.Unlock()
				return none, "tcp-no-peer"
			}
			l.ice.State = "tcp-opening"
			s.mu.Unlock()
			return remote, ""
		}
		s.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return none, "closed"
		case <-timer.C:
			return none, "tcp-no-peer"
		case <-l.changed:
		}
	}
}
