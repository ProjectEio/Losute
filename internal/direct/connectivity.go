package direct

import (
	"losute/internal/network"
	"sync/atomic"
	"time"

	pionstun "github.com/pion/stun/v4"
	"losute/internal/network/inventory"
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
	plan              atomic.Pointer[network.Plan]

	// The remaining fields are guarded by Session.mu.
	networkView    NetworkView
	mappingChanged time.Time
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

func (s *Session) installNetwork(snapshot inventory.Snapshot) *network.Plan {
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
	plan := network.NewPlan(s.ctx, snapshot, pool(false, udp4, tcp4), pool(true, udp6, tcp6), s.shouldDiscoverGateway(snapshot))
	s.mu.Lock()
	previous := s.plan.Swap(plan)
	s.networkView = NetworkView{Summary: snapshot.Summary,
		UDP4: pending(plan.IPv4.UDPCount()), UDP6: pending(plan.IPv6.UDPCount()),
		TCP4: pending(plan.IPv4.TCPCount()), TCP6: pending(plan.IPv6.TCPCount())}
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
		previous.Stop()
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
		if force || !next.Equal(s.plan.Load().Snapshot) {
			s.startMeasurements(s.installNetwork(next))
			s.wake.send()
		}
	}
}

func (s *Session) startMeasurements(plan *network.Plan) {
	if plan.GatewayEnabled {
		s.workers.Go(func() {
			if plan.DiscoverGateway(s.opts.discoverGateway) {
				s.wakeUnconnectedIPv4(plan)
			}
		})
	}
	for _, v6 := range []bool{false, true} {
		pool := plan.Family(v6)
		if pool.UDPCount() > 0 {
			s.workers.Go(func() { s.watchMappings(plan, v6) })
		}
		if pool.TCPCount() > 0 {
			s.workers.Go(func() { s.watchTCPMappings(plan, v6) })
		}
	}
}
