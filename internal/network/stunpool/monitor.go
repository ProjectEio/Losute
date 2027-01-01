package stunpool

import (
	"context"
	"net"
	"net/netip"
	"time"

	"losute/pkg/stun"
)

// IdleInterval bounds the time between normal background measurements.
const IdleInterval = 2 * time.Minute

// Monitor owns the long-lived observation socket. It has no access to the
// room, paired endpoints, virtual adapters or signaling messages.
type Monitor struct {
	IPv6     bool
	Resolver UDPResolver
	Open     func(bool) (net.PacketConn, error)
	Idle     func() bool
	Recheck  <-chan struct{}
}

func (p *Pool) WatchUDP(ctx context.Context, m Monitor, publish func(Observation)) {
	var conn net.PacketConn
	var previous Observation
	closeSocket := func() {
		if conn != nil {
			_ = conn.Close()
		}
		conn, previous = nil, Observation{}
	}
	defer closeSocket()
	for ctx.Err() == nil {
		if conn == nil {
			conn, _ = m.Open(m.IPv6)
		}
		if conn != nil {
			current, err := p.MeasureUDP(ctx, m.Resolver, m.IPv6, conn, previous)
			if ctx.Err() != nil {
				return
			}
			publish(current)
			if err != nil {
				closeSocket()
			} else if current.View.Replies > 0 {
				previous = current
			}
		} else {
			publish(Observation{View: stun.MappingView{Mode: "unknown", Pattern: "unobserved"}})
		}
		delay := 12 * time.Second
		if m.Idle() {
			delay = IdleInterval
		}
		if !waitObservation(ctx, m.Recheck, delay) {
			return
		}
	}
}

func waitObservation(ctx context.Context, recheck <-chan struct{}, delay time.Duration) bool {
	// Coalesce simultaneous outages without ignoring a request during cooldown.
	select {
	case <-ctx.Done():
		return false
	case <-time.After(500 * time.Millisecond):
	}
	select {
	case <-ctx.Done():
		return false
	case <-recheck:
	case <-time.After(delay):
	}
	return true
}

// WatchTCP never advertises its preflight socket. Each live peer gets a
// fresh measurement and retains its own binding throughout negotiation.
func (p *Pool) WatchTCP(ctx context.Context, ipv6 bool, accept func(netip.AddrPort) bool, publish func(Measurement)) {
	for round := 1; ctx.Err() == nil; round++ {
		result := p.MeasureTCP(ctx, ipv6, round, accept)
		if result.Binding != nil {
			_ = result.Binding.Close()
			result.Binding = nil
		}
		if ctx.Err() != nil {
			return
		}
		publish(result)
		delay := IdleInterval
		if result.View.Replies < 2 {
			delay = 30 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
