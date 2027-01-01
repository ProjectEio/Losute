// Package network owns the lifetime of one local routing snapshot.
// It never depends on a room, a peer or the dashboard.
package network

import (
	"context"

	"losute/internal/network/inventory"
	"losute/internal/network/portmap"
	"losute/internal/network/stunpool"
)

// A network change discards all protocol measurements, including server
// timing and port preservation. Active authenticated links outlive setup.
type Plan struct {
	Context    context.Context
	cancel     context.CancelFunc
	Snapshot   inventory.Snapshot
	IPv4, IPv6 *stunpool.Pool
	UDP, TCP   PortMapping

	GatewayEnabled bool
	gatewayReady   chan struct{}
	gateway        portmap.Target
}

func NewPlan(parent context.Context, snapshot inventory.Snapshot, v4, v6 *stunpool.Pool, gateway bool) *Plan {
	ctx, cancel := context.WithCancel(parent)
	p := &Plan{Context: ctx, cancel: cancel, Snapshot: snapshot, IPv4: v4, IPv6: v6, GatewayEnabled: gateway, gatewayReady: make(chan struct{})}
	p.UDP.singleServer = v4.UDPCount() == 1
	p.TCP.singleServer = v4.TCPCount() == 1
	if !gateway {
		close(p.gatewayReady)
	}
	return p
}

func (p *Plan) Stop() { p.cancel() }

func (p *Plan) Family(v6 bool) *stunpool.Pool {
	if v6 {
		return p.IPv6
	}
	return p.IPv4
}

// Bind setup work to the peer and the interface that produced its offer.
// Once activated, the data path uses the peer lifetime alone.
func (p *Plan) Setup(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(p.Context, cancel)
	if p.Context.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}
