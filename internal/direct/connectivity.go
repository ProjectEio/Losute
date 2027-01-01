package direct

import (
	"context"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	pionstun "github.com/pion/stun/v4"
	"losute/internal/network/inventory"
	"losute/internal/network/portmap"
	"losute/internal/network/stunpool"
	"losute/pkg/stun"
)

// NetworkView exposes counts and mapping patterns without local IPs, interface names or DHCP IDs.
type NetworkView struct {
	inventory.Summary
	UDP4, UDP6, TCP4, TCP6 stun.MappingView
}

type networkState struct {
	networks          transports
	urls, tcpServers  []*pionstun.URI
	tcpSlots          chan struct{}
	recheck, recheck6 notice
	rescan, reconnect notice
	plan              atomic.Pointer[networkPlan]

	// The remaining fields are guarded by Session.mu.
	networkView    NetworkView
	mappingChanged time.Time
}

// A route change replaces the entire discovery plan. Requests completing
// late can only affect the health history of the old interface.
type networkPlan struct {
	ctx            context.Context
	cancel         context.CancelFunc
	snapshot       inventory.Snapshot
	v4, v6         *stunpool.Pool
	gatewayEnabled bool
	gatewayReady   chan struct{}

	autoMu       sync.Mutex
	gateway      portmap.Target
	staticLocal  netip.Addr
	staticPublic netip.Addr
}

func (p *networkPlan) family(v6 bool) *stunpool.Pool {
	if v6 {
		return p.v6
	}
	return p.v4
}

func (p *networkPlan) gatewayDone() bool {
	select {
	case <-p.gatewayReady:
		return true
	default:
		return false
	}
}

func (p *networkPlan) gatewayTarget() portmap.Target {
	p.autoMu.Lock()
	defer p.autoMu.Unlock()
	return p.gateway
}

func (p *networkPlan) setGateway(t portmap.Target) {
	p.autoMu.Lock()
	p.gateway = t
	p.autoMu.Unlock()
}

func (p *networkPlan) waitGateway(ctx context.Context, limit time.Duration) portmap.Target {
	if !p.gatewayEnabled {
		return portmap.Target{}
	}
	select {
	case <-p.gatewayReady:
		return p.gatewayTarget()
	default:
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-p.gatewayReady:
		return p.gatewayTarget()
	case <-ctx.Done():
	case <-p.ctx.Done():
	case <-timer.C:
	}
	return p.gatewayTarget()
}

func (p *networkPlan) autoNAT1To1() (netip.Addr, netip.Addr) {
	p.autoMu.Lock()
	defer p.autoMu.Unlock()
	return p.staticLocal, p.staticPublic
}

func (p *networkPlan) setAutoNAT1To1(local, public netip.Addr) bool {
	p.autoMu.Lock()
	defer p.autoMu.Unlock()
	if p.staticLocal == local && p.staticPublic == public {
		return false
	}
	p.staticLocal, p.staticPublic = local, public
	return true
}

func (s *Session) shouldDiscoverGateway(snapshot inventory.Snapshot) bool {
	if s.opts.LoopbackOnly || s.networks&(udp4|tcp4) == 0 {
		return false
	}
	if s.opts.discoverGateway != nil {
		return true
	}
	if s.opts.iceNet != nil {
		return false
	}
	if len(snapshot.PrivateIPv4Gateways()) > 0 {
		return true
	}
	// On real systems whose routing API did not enumerate gateways, allow SSDP
	// discovery as long as at least one private IPv4 interface is present.
	return s.opts.NetworkSource == nil && len(snapshot.PrivateIPv4Addrs()) > 0
}

func (s *Session) initNetwork() {
	var snapshot inventory.Snapshot
	if !s.opts.LoopbackOnly && s.opts.iceNet == nil {
		s.rescan, s.reconnect = make(notice, 1), make(notice, 1)
		snapshot = inventory.Capture(s.opts.NetworkSource)
	}
	s.installNetwork(snapshot)
}

func pending(count int) stun.MappingView {
	if count == 0 {
		return stun.MappingView{}
	}
	return stun.MappingView{Pattern: "pending"}
}

func (s *Session) installNetwork(snapshot inventory.Snapshot) *networkPlan {
	ctx, cancel := context.WithCancel(s.ctx)
	enabled := s.shouldDiscoverGateway(snapshot)
	ready := make(chan struct{})
	if !enabled {
		close(ready)
	}
	plan := &networkPlan{
		ctx:            ctx,
		cancel:         cancel,
		snapshot:       snapshot,
		gatewayEnabled: enabled,
		gatewayReady:   ready,
	}
	pool := func(ipv6 bool, udpBit, tcpBit transports) *stunpool.Pool {
		udp, tcp := s.urls, s.tcpServers
		if s.networks&udpBit == 0 {
			udp = nil
		}
		if s.networks&tcpBit == 0 {
			tcp = nil
		}
		return stunpool.ForFamily(udp, tcp, ipv6, snapshot.PublicRoute(ipv6))
	}
	plan.v4 = pool(false, udp4, tcp4)
	plan.v6 = pool(true, udp6, tcp6)
	s.mu.Lock()
	previous := s.plan.Swap(plan)
	s.networkView = NetworkView{Summary: snapshot.Summary,
		UDP4: pending(plan.v4.UDPCount()), UDP6: pending(plan.v6.UDPCount()),
		TCP4: pending(plan.v4.TCPCount()), TCP6: pending(plan.v6.TCPCount())}
	if previous != nil {
		s.mappingChanged = time.Time{}
		for _, p := range s.peers {
			for _, l := range p.paths {
				l.tcpObserved = time.Time{}
				l.tcpMapping = ""
				if l.out == nil || l.sample.Stalled {
					l.changed.send()
				}
			}
		}
	}
	s.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	return plan
}

// NetworkChanged and Reconnect share the discovery worker. Android can
// report the same link several times. Only a user request forces a refresh
// when the actual addresses and default routes have not changed.
func (s *Session) NetworkChanged() { s.rescan.send() }
func (s *Session) Reconnect()      { s.reconnect.send() }

func (s *Session) startDiscovery() {
	if s.opts.LoopbackOnly {
		return
	}
	s.startMeasurements(s.plan.Load())
	if s.rescan != nil {
		s.workers.Go(s.watchNetwork)
	}
}

func (s *Session) watchNetwork() {
	ticker := time.NewTicker(12 * time.Second)
	defer ticker.Stop()
	for {
		force := false
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		case <-s.rescan:
		case <-s.reconnect:
			force = true
		}
		next := inventory.Capture(s.opts.NetworkSource)
		if s.ctx.Err() != nil {
			return
		}
		if force || !next.Equal(s.plan.Load().snapshot) {
			s.startMeasurements(s.installNetwork(next))
			s.wake.send()
		}
	}
}

// Bind setup work to the peer and the interface that produced its offer.
// Once activated, the data path uses the peer lifetime alone.
func (p *networkPlan) setup(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(p.ctx, cancel)
	if p.ctx.Err() != nil {
		cancel()
	}
	return ctx, func() { stop(); cancel() }
}

func (s *Session) startMeasurements(plan *networkPlan) {
	if plan.gatewayEnabled {
		s.workers.Go(func() { s.discoverGateway(plan) })
	}
	for _, v6 := range []bool{false, true} {
		pool := plan.family(v6)
		if pool.UDPCount() > 0 {
			s.workers.Go(func() { s.watchMappings(plan, v6) })
		}
		if pool.TCPCount() > 0 {
			s.workers.Go(func() {
				pool.WatchTCP(plan.ctx, v6, publicTCP, func(m stunpool.Measurement) {
					s.mu.Lock()
					if s.plan.Load() != plan || plan.ctx.Err() != nil {
						s.mu.Unlock()
						return
					}
					if v6 {
						s.networkView.TCP6 = m.View
					} else {
						s.networkView.TCP4 = m.View
					}
					s.mu.Unlock()
					if !v6 {
						s.recordAutoNAT1To1(plan, false, m.View, m.Local, m.Latest)
					}
				})
			})
		}
	}
}
