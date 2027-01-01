package discovery

import (
	"context"
	"net"
	"net/netip"
	"time"

	"losute/pkg/stun"
)

// Observation is local to one socket. Only View is suitable for a dashboard.
// Latest is for the matching peer offer, never for another socket.
type Observation struct {
	View     stun.MappingView
	Latest   netip.AddrPort `json:"-"`
	bindings stun.Bindings
}

// MeasureUDP is shared by preflight, periodic checks and live offers. Pass a
// previous observation only when the socket and route are unchanged.
func (p *Pool) MeasureUDP(ctx context.Context, resolver UDPResolver, ipv6 bool, conn net.PacketConn, previous Observation) (Observation, error) {
	servers, record := p.Resolve(ctx, resolver, ipv6)
	current, err := stun.Observe(ctx, conn, servers, 900*time.Millisecond, ipv6)
	if ctx.Err() != nil {
		return Observation{}, ctx.Err()
	}
	record(current)
	view, latest := current.Analyze(servers, previous.bindings)
	return Observation{View: view, Latest: latest, bindings: current}, err
}
