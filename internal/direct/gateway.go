package direct

import (
	"context"
	"net/netip"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/portmap"
)

func (s *Session) gatewayState(l *path, user, state string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l.local.User == user {
		l.ice.Gateway = state
	}
}

// discoverGateway automatically locates the local private IPv4 gateway's
// PCP, NAT-PMP, or UPnP IGD control endpoint for the active network plan.
func (s *Session) discoverGateway(plan *networkPlan) {
	defer close(plan.gatewayReady)
	raw := plan.snapshot.PrivateIPv4Gateways()
	routes := make([]portmap.RouteEntry, len(raw))
	for i, r := range raw {
		routes[i] = portmap.RouteEntry{Local: r.Local, Gateway: r.Gateway, Default: r.Default}
	}
	discover := portmap.Discover
	if s.opts.discoverGateway != nil {
		discover = s.opts.discoverGateway
	}
	target, err := discover(plan.ctx, routes)
	if err != nil || !target.Available() || plan.ctx.Err() != nil {
		return
	}
	plan.setGateway(target)
	s.mu.Lock()
	if s.plan.Load() == plan {
		for _, p := range s.peers {
			for _, name := range []string{"udp4", "tcp4"} {
				if l := p.paths[name]; l != nil && l.out == nil {
					l.changed.send()
				}
			}
		}
	}
	s.mu.Unlock()
}

// An external address is another way to reach the same socket. Only
// announce it to the other side, never bind it on the local machine.
func mappedCandidate(n ice.NetworkType, ep netip.AddrPort) (ice.Candidate, error) {
	if n.IsTCP() {
		return ice.NewCandidateHost(&ice.CandidateHostConfig{Network: n.String(), Address: ep.Addr().String(), Port: int(ep.Port()), Component: 1, TCPType: ice.TCPTypePassive})
	}
	return ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{Network: n.String(), Address: ep.Addr().String(), Port: int(ep.Port()), Component: 1, RelAddr: "0.0.0.0"})
}

func (s *Session) gatewayCandidate(ctx context.Context, p *peer, l *path, user string, n ice.NetworkType, target portmap.Target, ep netip.AddrPort, done chan struct{}) {
	s.gatewayState(l, user, "申请中")
	lease, err := target.Open(ctx, ep, n.IsTCP())
	if err != nil {
		s.gatewayState(l, user, "未获映射")
		close(done)
		return
	}
	defer func() { _ = lease.Close() }()
	c, err := mappedCandidate(n, lease.External)
	s.mu.Lock()
	frozen := l.local.User != user || l.local.Complete
	s.mu.Unlock()
	if err != nil || frozen || ctx.Err() != nil {
		s.gatewayState(l, user, "未采用")
		close(done)
		return
	}
	s.gather(p, l, user, c.Marshal())
	s.gatewayState(l, user, lease.Method)
	close(done)
	external := lease.External
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(lease.Lifetime / 2):
		}
		if err := lease.Renew(ctx); err != nil || lease.External != external {
			// A completed ICE description is immutable. Only a fresh
			// generation may advertise the changed endpoint.
			s.gatewayState(l, user, "租约失效")
			return
		}
	}
}
