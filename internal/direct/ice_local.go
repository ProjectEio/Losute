package direct

import (
	"context"
	"net/netip"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/network"
	"losute/internal/network/portmap"
)

// One collector belongs to one ICE generation. Pion delivers candidates
// serially. Only the gateway lease runs concurrently and signals when its
// initial mapping decision has been published.
type localCandidates struct {
	session *Session
	peer    *peer
	path    *path
	network ice.NetworkType
	user    string
	plan    *network.Plan

	hosts       map[netip.Addr]netip.AddrPort
	mappingSent bool
	mapped      <-chan struct{}
}

func (s *Session) candidateHandler(ctx context.Context, p *peer, l *path, n ice.NetworkType, user string, plan *network.Plan) func(ice.Candidate) {
	g := localCandidates{session: s, peer: p, path: l, network: n, user: user, plan: plan}
	return func(c ice.Candidate) {
		if c == nil {
			g.finish(ctx)
			return
		}
		if !s.allowed(c, n) {
			return
		}
		if !s.opts.LoopbackOnly && plan != nil && c.Type() == ice.CandidateTypeHost {
			if addr, err := netip.ParseAddr(c.Address()); err != nil || !plan.Snapshot.AllowHostIP(addr) {
				return
			}
		}
		s.gather(p, l, user, c.Marshal())
		if plan != nil && n.IsIPv4() && c.Type() == ice.CandidateTypeHost {
			g.addHost(ctx, c)
		}
	}
}

func (g *localCandidates) addHost(ctx context.Context, c ice.Candidate) {
	ip, err := netip.ParseAddr(c.Address())
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return
	}
	ep := netip.AddrPortFrom(ip, uint16(c.Port()))
	if g.hosts == nil {
		g.hosts = make(map[netip.Addr]netip.AddrPort, 2)
	}
	if _, exists := g.hosts[ip]; !exists {
		g.hosts[ip] = ep
	}
	g.emitPortMapping()
	if g.canMap(ctx) && g.plan.GatewayDone() {
		target := g.plan.GatewayTarget()
		if target.Available() && target.Local == ip {
			g.startMapping(ctx, target, ep)
		}
	}
}

func (g *localCandidates) emitPortMapping() {
	if g.mappingSent || len(g.hosts) == 0 {
		return
	}
	mapping := &g.plan.UDP
	if g.network.IsTCP() {
		mapping = &g.plan.TCP
	}
	local, public := mapping.Current(time.Now())
	ep, ok := g.hosts[local]
	if !ok || !public.IsValid() {
		return
	}
	external, err := mappedCandidate(g.network, netip.AddrPortFrom(public, ep.Port()))
	if err == nil {
		g.session.gather(g.peer, g.path, g.user, external.Marshal())
		g.mappingSent = true
	}
}

func (g *localCandidates) canMap(ctx context.Context) bool {
	return g.mapped == nil && len(g.hosts) != 0 && g.plan.GatewayEnabled && ctx.Err() == nil
}

func (g *localCandidates) startMapping(ctx context.Context, target portmap.Target, ep netip.AddrPort) {
	done := make(chan struct{})
	g.mapped = done
	g.session.workers.Go(func() {
		g.gatewayCandidate(ctx, target, ep, done)
	})
}

func (g *localCandidates) finish(ctx context.Context) {
	g.emitPortMapping()
	if g.canMap(ctx) {
		target := g.plan.WaitGateway(ctx, 1500*time.Millisecond)
		if target.Available() {
			if ep, ok := g.hosts[target.Local]; ok {
				g.startMapping(ctx, target, ep)
			}
		}
	}
	if g.mapped != nil {
		select {
		case <-ctx.Done():
			return
		case <-g.mapped:
		}
	}
	g.session.gather(g.peer, g.path, g.user, "")
}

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
	} else if !o.addCandidate(l.ice.Network, raw) {
		return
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
