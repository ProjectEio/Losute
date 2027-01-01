package stunpool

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
	Local   netip.AddrPort   `json:"-"`
	Latest  netip.AddrPort   `json:"-"`
	View    stun.MappingView
}

// MeasureTCP samples configured servers in order from one local endpoint.
// A failed or duplicate alternate does not invalidate an existing mapping.
// The same budget applies whether the catalog contains five hosts or 500.
func (p *Pool) MeasureTCP(parent context.Context, ipv6 bool, gen int, accept func(netip.AddrPort) bool) Measurement {
	ctx, cancel := context.WithTimeout(parent, 6*time.Second)
	defer cancel()
	b, primary := p.primaryTCP(ctx, ipv6, gen, accept)
	if b == nil {
		view, _ := stun.Bindings(nil).Analyze(nil, nil)
		return Measurement{View: view}
	}
	dst := b.Server()
	samples := stun.Bindings{dst: b.Mapped()}
	order := []netip.AddrPort{dst}
	used := map[netip.Addr]bool{dst.Addr(): true}
	for _, srv := range p.tcpServers(gen, primary, 5) {
		if ctx.Err() != nil || len(samples) >= maxObserveSTUN {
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
	view, latest := samples.Analyze(order, nil)
	return Measurement{Binding: b, Local: b.Local(), Latest: latest, View: view}
}

func (p *Pool) primaryTCP(ctx context.Context, ipv6 bool, gen int, accept func(netip.AddrPort) bool) (*tcpopen.Binding, string) {
	for _, srv := range p.tcpServers(gen, "", 5) {
		if ctx.Err() != nil {
			return nil, ""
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
		return b, srv
	}
	return nil, ""
}
