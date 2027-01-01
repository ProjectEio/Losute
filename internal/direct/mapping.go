package direct

import (
	"net"
	"net/netip"
	"time"

	"losute/internal/discovery"
	"losute/pkg/stun"
)

var sharedCGNAT = netip.MustParsePrefix("100.64.0.0/10")

func (s *Session) observationSocket(v6 bool) (net.PacketConn, error) {
	network := "udp4"
	if v6 {
		network = "udp6"
	}
	if s.opts.iceNet != nil {
		return s.opts.iceNet.ListenUDP(network, &net.UDPAddr{})
	}
	return net.ListenUDP(network, nil)
}

func (s *Session) watchMappings(plan *networkPlan, v6 bool) {
	pool := plan.family(v6)
	recheck := s.recheck
	if v6 {
		recheck = s.recheck6
	}
	idle := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.peers) == 0
	}
	monitor := discovery.Monitor{IPv6: v6, Resolver: s.opts.iceNet, Open: s.observationSocket, Idle: idle, Recheck: recheck}
	first := true
	pool.WatchUDP(plan.ctx, monitor, func(obs discovery.Observation) {
		s.recordObservation(plan, v6, obs.View)
		if !v6 {
			s.recordAutoNAT1To1(plan, true, obs.View, obs.Local, obs.Latest)
		}
		// Avoid competing with the ordered first round for NAT allocations.
		if first && s.opts.iceNet == nil && plan.ctx.Err() == nil {
			s.workers.Go(func() { pool.Warm(plan.ctx, v6) })
		}
		first = false
	})
}

func (s *Session) recordObservation(plan *networkPlan, v6 bool, view stun.MappingView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plan.Load() != plan || plan.ctx.Err() != nil {
		return
	}
	current := &s.networkView.UDP4
	if v6 {
		current = &s.networkView.UDP6
	} else if view.Changes != 0 {
		s.mappingChanged = time.Now()
		for _, p := range s.peers {
			if l := p.paths["udp4"]; l != nil && l.out == nil {
				l.changed.send()
			}
		}
	}
	view.Changes += current.Changes
	*current = view
}

func isPublicIPv4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !sharedCGNAT.Contains(ip)
}

// recordAutoNAT1To1 automatically detects port-preserving 1:1 NAT (such as
// cloud EIP, router DMZ, or static 1:1 NAT) from STUN observations without
// manual NAT1To1 configuration.
func (s *Session) recordAutoNAT1To1(plan *networkPlan, isUDP bool, view stun.MappingView, local, latest netip.AddrPort) {
	if s.plan.Load() != plan || plan.ctx.Err() != nil || !latest.IsValid() || local.Port() == 0 {
		return
	}
	if !isPublicIPv4(latest.Addr()) || local.Port() != latest.Port() || view.Exits != 1 {
		return
	}
	singlePool := (isUDP && plan.v4.UDPCount() == 1) || (!isUDP && plan.v4.TCPCount() == 1)
	if view.Mode != "consistent" && !(view.Mode == "single" && singlePool) {
		return
	}
	localIP := s.resolvePrivateIPv4(plan, local.Addr(), latest.Addr())
	if !localIP.IsValid() {
		return
	}
	if !plan.setAutoNAT1To1(localIP, latest.Addr()) {
		return
	}
	s.mu.Lock()
	if s.plan.Load() == plan {
		for _, p := range s.peers {
			for _, name := range []string{"udp4", "tcp4"} {
				if l := p.paths[name]; l != nil && l.out == nil {
					l.changed.send()
				}
			}
		}
	}
	s.mu.Unlock()
}

func (s *Session) resolvePrivateIPv4(plan *networkPlan, observed, remote netip.Addr) netip.Addr {
	if observed.Is4() && observed.IsPrivate() {
		return observed
	}
	if gws := plan.snapshot.PrivateIPv4Gateways(); len(gws) > 0 {
		return gws[0].Local
	}
	if addrs := plan.snapshot.PrivateIPv4Addrs(); len(addrs) > 0 {
		return addrs[0]
	}
	if s.opts.iceNet != nil {
		if ifaces, err := s.opts.iceNet.Interfaces(); err == nil {
			for _, iface := range ifaces {
				addrs, err := iface.Addrs()
				if err != nil {
					continue
				}
				for _, a := range addrs {
					ipNet, ok := a.(*net.IPNet)
					if !ok {
						continue
					}
					ip, ok := netip.AddrFromSlice(ipNet.IP)
					if ok && ip.Unmap().Is4() && ip.Unmap().IsPrivate() {
						return ip.Unmap()
					}
				}
			}
		}
		return netip.Addr{}
	}
	// Dialing UDP queries the OS routing table without sending any datagram.
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(remote, 3478)))
	if err != nil {
		return netip.Addr{}
	}
	defer func() { _ = c.Close() }()
	ip := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	if ip.Is4() && ip.IsPrivate() {
		return ip
	}
	return netip.Addr{}
}
