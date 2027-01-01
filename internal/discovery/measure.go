package discovery

import (
	"context"
	"net/netip"
	"time"

	"losute/internal/tcpopen"
	"losute/pkg/stun"
)

// Binding is kept only by a live TCP attempt. A room-wide observation has to
// close it and may publish only its aggregate View, never its mapped port.
type Measurement struct {
	Binding *tcpopen.Binding `json:"-"`
	Latest  netip.AddrPort   `json:"-"`
	View    stun.MappingView
}

// MeasureTCP samples configured servers in order from one local endpoint.
// A failed or duplicate alternate does not invalidate an existing mapping.
// The same budget applies whether the catalog contains five hosts or 500.
func (p *Pool) MeasureTCP(parent context.Context, ipv6 bool, gen int, accept func(netip.AddrPort) bool) Measurement {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	var result Measurement
	samples := make(stun.Bindings)
	var order []netip.AddrPort
	used := make(map[netip.Addr]bool)
	var primary string
	for _, srv := range p.TCPCandidates(gen, "", 5) {
		if ctx.Err() != nil {
			break
		}
		attempt, stop := context.WithTimeout(ctx, 1600*time.Millisecond)
		start := time.Now()
		b, err := tcpopen.Discover(attempt, srv, ipv6)
		stop()
		if err != nil || !accept(b.Mapped()) {
			if b != nil {
				_ = b.Close()
			}
			if ctx.Err() == nil {
				p.RecordTCP(srv, 0, false)
			}
			continue
		}
		p.RecordTCP(srv, time.Since(start), true)
		result.Binding, primary = b, srv
		dst := b.Server()
		used[dst.Addr()] = true
		order = append(order, dst)
		samples[dst] = b.Mapped()
		break
	}
	if b := result.Binding; b != nil {
		for _, srv := range p.TCPCandidates(gen, primary, 5) {
			if ctx.Err() != nil || len(order) >= 4 {
				break
			}
			attempt, stop := context.WithTimeout(ctx, 1100*time.Millisecond)
			start := time.Now()
			dst, mapped, err := b.Observe(attempt, srv)
			stop()
			if used[dst.Addr()] {
				continue
			}
			if err != nil || !accept(mapped) {
				if ctx.Err() == nil {
					p.RecordTCP(srv, 0, false)
				}
				// An unsuccessful alternate can still have consumed a mapping.
				order = append(order, netip.AddrPort{})
				continue
			}
			p.RecordTCP(srv, time.Since(start), true)
			used[dst.Addr()] = true
			order = append(order, dst)
			samples[dst] = mapped
		}
	}
	result.View, result.Latest = samples.Analyze(order, nil)
	return result
}
