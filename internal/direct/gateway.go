package direct

import (
	"context"
	"net/netip"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/network/portmap"
)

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
	s.wakeUnconnectedIPv4(plan)
}

// An external address is another way to reach the same socket. Only
// announce it to the other side, never bind it on the local machine.
func mappedCandidate(n ice.NetworkType, ep netip.AddrPort) (ice.Candidate, error) {
	if n.IsTCP() {
		return ice.NewCandidateHost(&ice.CandidateHostConfig{
			Network: n.String(), Address: ep.Addr().String(), Port: int(ep.Port()),
			Component: 1, TCPType: ice.TCPTypePassive,
		})
	}
	return ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
		Network: n.String(), Address: ep.Addr().String(), Port: int(ep.Port()),
		Component: 1, RelAddr: "0.0.0.0",
	})
}

func (g *localCandidates) gatewayState(state string) {
	g.session.mu.Lock()
	defer g.session.mu.Unlock()
	if g.path.local.User == g.user {
		g.path.ice.Gateway = state
	}
}

// Gathering only waits for the initial decision. A published lease stays
// alive until this generation ends or the gateway changes the endpoint.
func (g *localCandidates) gatewayCandidate(ctx context.Context, target portmap.Target, ep netip.AddrPort, done chan<- struct{}) {
	g.gatewayState("申请中")
	lease, err := target.Open(ctx, ep, g.network.IsTCP())
	if err != nil {
		g.gatewayState("未获映射")
		close(done)
		return
	}
	defer func() { _ = lease.Close() }()
	published := g.publishLease(ctx, lease)
	close(done)
	if !published {
		return
	}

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
			g.gatewayState("租约失效")
			return
		}
	}
}

func (g *localCandidates) publishLease(ctx context.Context, lease *portmap.Lease) bool {
	c, err := mappedCandidate(g.network, lease.External)
	g.session.mu.Lock()
	frozen := g.path.local.User != g.user || g.path.local.Complete
	g.session.mu.Unlock()
	if err != nil || frozen || ctx.Err() != nil {
		g.gatewayState("未采用")
		return false
	}
	g.session.gather(g.peer, g.path, g.user, c.Marshal())
	g.gatewayState(lease.Method)
	return true
}
