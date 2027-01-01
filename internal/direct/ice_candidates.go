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

func (s *Session) candidateHandler(ctx context.Context, p *peer, l *path, n ice.NetworkType, user string, localIP netip.Addr) func(ice.Candidate) {
	// Pion delivers candidates serially. An opt-in gateway request may
	// run alongside checks but must finish before end-of-candidates.
	var mapped chan struct{}
	return func(c ice.Candidate) {
		if c == nil {
			if mapped != nil {
				select {
				case <-ctx.Done():
					return
				case <-mapped:
				}
			}
			s.gather(p, l, user, "")
		} else if s.allowed(c, n) {
			s.gather(p, l, user, c.Marshal())
			if n.IsIPv4() && c.Type() == ice.CandidateTypeHost && s.staticLocal.IsValid() && c.Address() == s.staticLocal.String() {
				ep := netip.AddrPortFrom(s.staticPublic, uint16(c.Port()))
				if external, err := mappedCandidate(n, ep); err == nil {
					s.gather(p, l, user, external.Marshal())
				}
			}
			if mapped == nil && localIP.IsValid() && c.Type() == ice.CandidateTypeHost && c.Address() == localIP.String() {
				if ctx.Err() != nil {
					return
				}
				mapped = make(chan struct{})
				ep := netip.AddrPortFrom(localIP, uint16(c.Port()))
				s.workers.Go(func() { s.gatewayCandidate(ctx, p, l, user, n, ep, mapped) })
			}
		}
	}
}
