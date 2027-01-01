package network

import (
	"context"
	"time"

	"losute/internal/network/portmap"
)

// DiscoverGateway runs once per enabled plan. Closing gatewayReady
// publishes the immutable result to every waiting transport.
func (p *Plan) DiscoverGateway(discover func(context.Context, []portmap.RouteEntry) (portmap.Target, error)) bool {
	defer close(p.gatewayReady)
	raw := p.Snapshot.PrivateIPv4Gateways()
	routes := make([]portmap.RouteEntry, len(raw))
	for i, r := range raw {
		routes[i] = portmap.RouteEntry(r)
	}
	if discover == nil {
		discover = portmap.Discover
	}
	target, err := discover(p.Context, routes)
	if err != nil || !target.Available() || p.Context.Err() != nil {
		return false
	}
	p.gateway = target
	return true
}

func (p *Plan) GatewayDone() bool {
	select {
	case <-p.gatewayReady:
		return true
	default:
		return false
	}
}

func (p *Plan) GatewayTarget() portmap.Target {
	if p.GatewayDone() {
		return p.gateway
	}
	return portmap.Target{}
}

func (p *Plan) WaitGateway(ctx context.Context, limit time.Duration) portmap.Target {
	select {
	case <-p.gatewayReady:
		return p.gateway
	case <-ctx.Done():
	case <-p.Context.Done():
	case <-time.After(limit):
	}
	return portmap.Target{}
}
