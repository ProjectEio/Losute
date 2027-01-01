package stunpool

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"time"

	"losute/pkg/stun"
)

// Observation is local to one socket. Only View is suitable for a dashboard.
// Latest and Local are for local NAT classification and the matching peer
// offer, never for another socket or external status output.
type Observation struct {
	View     stun.MappingView
	Local    netip.AddrPort `json:"-"`
	Latest   netip.AddrPort `json:"-"`
	bindings stun.Bindings
	order    []netip.AddrPort
}

// RTT changes may reorder the same set of services. A socket that is
// reusing its existing mappings must keep their original sampling order.
// Resolve has already deduplicated endpoints. A new set uses its new order.
func (o Observation) sampleOrder(servers []netip.AddrPort) []netip.AddrPort {
	if len(servers) != len(o.order) {
		return servers
	}
	for _, server := range servers {
		if !slices.Contains(o.order, server) {
			return servers
		}
	}
	return o.order
}

// MeasureUDP is shared by preflight, periodic checks and live offers. Pass a
// previous observation only when the socket and route are unchanged.
func (p *Pool) MeasureUDP(ctx context.Context, resolver UDPResolver, ipv6 bool, conn net.PacketConn, previous Observation) (Observation, error) {
	servers, record := p.Resolve(ctx, resolver, ipv6)
	servers = previous.sampleOrder(servers)
	current, err := stun.Observe(ctx, conn, servers, 900*time.Millisecond, ipv6)
	if ctx.Err() != nil {
		return Observation{}, ctx.Err()
	}
	record(current)
	view, latest := current.Analyze(servers, previous.bindings)
	var local netip.AddrPort
	if udp, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		ap := udp.AddrPort()
		local = netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
	}
	return Observation{View: view, Local: local, Latest: latest, bindings: current.Bindings, order: servers}, err
}
