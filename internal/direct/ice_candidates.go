package direct

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"time"

	"github.com/pion/ice/v4"
)

// A late callback from a closed agent must not append to the next
// generation. Complete freezes the prefix, including on early nomination.
func (s *Session) gather(p *peer, l *path, user string, raw string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := &l.local
	if p.ctx.Err() != nil || o.User != user || o.Complete {
		return
	}
	if raw == "" {
		o.Complete = true
	} else {
		if len(o.Candidates) >= maxCandidates || slices.Contains(o.Candidates, raw) {
			return
		}
		// Previous snapshots may still be marshaled outside the lock.
		o.Candidates = append(o.Candidates, raw)
	}
	if l.publishable() {
		p.dirty++
		if l.remote.Generation != o.Generation || !l.remote.Complete {
			s.fastUntil = time.Now().Add(2200 * time.Millisecond)
		}
		s.wake.send()
	}
	l.changed.send()
}

func (s *Session) allowed(c ice.Candidate, n ice.NetworkType) bool {
	if c.NetworkType() != n || c.Component() != 1 || c.Port() < 1024 || c.Port() > 65535 {
		return false
	}
	if n.IsTCP() && c.TCPType() != ice.TCPTypePassive {
		return false // Pion creates the corresponding active side on demand.
	}
	if c.Type() != ice.CandidateTypeHost && !(n.IsUDP() && c.Type() == ice.CandidateTypeServerReflexive) {
		return false
	}
	ip := net.ParseIP(c.Address())
	if v4 := ip.To4(); s.opts.Access != "" && v4 != nil && v4[0] == 10 && v4[1] == 0 && v4[2] == s.lan.prefix[2] {
		return false
	}
	if s.opts.LoopbackOnly {
		return ip.IsLoopback()
	}
	return ip.IsGlobalUnicast()
}

// Remote snapshots have been checked by offer.advances. Only submit
// their new suffix to the current agent, including during ICE checks.
type remoteFeed struct {
	read     int
	accepted []ice.Candidate
}

func (f *remoteFeed) apply(s *Session, n ice.NetworkType, o offer, add func(ice.Candidate) error) {
	for _, raw := range o.Candidates[f.read:] {
		f.read++
		c, err := ice.UnmarshalCandidate(raw)
		if err != nil || !s.allowed(c, n) || slices.ContainsFunc(f.accepted, c.Equal) {
			continue
		}
		if add(c) == nil {
			f.accepted = append(f.accepted, c)
		}
	}
}

func (s *Session) candidateHandler(ctx context.Context, p *peer, l *path, n ice.NetworkType, user string, plan *networkPlan) func(ice.Candidate) {
	// Pion delivers candidates serially. An automatic gateway mapping request
	// runs alongside checks and completes before end-of-candidates.
	var mapped chan struct{}
	var hostEPs map[netip.Addr]netip.AddrPort
	var staticSent bool
	emitAutoStatic := func() {
		if staticSent || !n.IsIPv4() || plan == nil {
			return
		}
		staticLocal, staticPublic := plan.autoNAT1To1()
		if !staticLocal.IsValid() || !staticPublic.IsValid() {
			return
		}
		ep, ok := hostEPs[staticLocal]
		if !ok {
			return
		}
		if external, err := mappedCandidate(n, netip.AddrPortFrom(staticPublic, ep.Port())); err == nil {
			s.gather(p, l, user, external.Marshal())
			staticSent = true
		}
	}
	return func(c ice.Candidate) {
		if c == nil {
			emitAutoStatic()
			if mapped == nil && n.IsIPv4() && plan != nil && plan.gatewayEnabled && len(hostEPs) > 0 && ctx.Err() == nil {
				target := plan.waitGateway(ctx, 1500*time.Millisecond)
				if target.Available() {
					ep, ok := hostEPs[target.Local]
					if !ok && len(hostEPs) == 1 {
						for _, only := range hostEPs {
							ep, ok = only, true
						}
					}
					if ok {
						mapped = make(chan struct{})
						s.workers.Go(func() { s.gatewayCandidate(ctx, p, l, user, n, target, ep, mapped) })
					}
				}
			}
			if mapped != nil {
				select {
				case <-ctx.Done():
					return
				case <-mapped:
				}
			}
			s.gather(p, l, user, "")
			return
		}
		if !s.allowed(c, n) {
			return
		}
		s.gather(p, l, user, c.Marshal())
		if c.Type() != ice.CandidateTypeHost || !n.IsIPv4() {
			return
		}
		ip, err := netip.ParseAddr(c.Address())
		if err != nil || !ip.Is4() || !ip.IsPrivate() {
			return
		}
		ep := netip.AddrPortFrom(ip, uint16(c.Port()))
		if hostEPs == nil {
			hostEPs = make(map[netip.Addr]netip.AddrPort, 2)
		}
		if _, exists := hostEPs[ip]; !exists {
			hostEPs[ip] = ep
		}
		emitAutoStatic()
		if mapped != nil || plan == nil || !plan.gatewayEnabled || !plan.gatewayDone() || ctx.Err() != nil {
			return
		}
		target := plan.gatewayTarget()
		if !target.Available() || target.Local != ip {
			return
		}
		mapped = make(chan struct{})
		s.workers.Go(func() { s.gatewayCandidate(ctx, p, l, user, n, target, ep, mapped) })
	}
}
