package direct

import (
	"net"
	"net/netip"
	"time"

	"losute/internal/network"
	"losute/internal/network/stunpool"
	"losute/pkg/route"
	"losute/pkg/stun"
)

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

func (s *Session) watchMappings(plan *network.Plan, v6 bool) {
	pool := plan.Family(v6)
	recheck := s.recheck
	if v6 {
		recheck = s.recheck6
	}
	idle := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.peers) == 0
	}
	monitor := stunpool.Monitor{IPv6: v6, Resolver: s.opts.iceNet, Open: s.observationSocket, Idle: idle, Recheck: recheck}
	first := true
	pool.WatchUDP(plan.Context, monitor, func(obs stunpool.Observation) {
		s.recordObservation(plan, v6, obs.View)
		if !v6 {
			s.recordPortMapping(plan, &plan.UDP, obs.View, obs.Local, obs.Latest)
		}
		// Avoid competing with the ordered first round for NAT allocations.
		if first && s.opts.iceNet == nil && plan.Context.Err() == nil {
			s.workers.Go(func() { pool.Warm(plan.Context, v6) })
		}
		first = false
	})
}

func (s *Session) recordObservation(plan *network.Plan, v6 bool, view stun.MappingView) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plan.Load() != plan || plan.Context.Err() != nil {
		return
	}
	current := &s.networkView.UDP4
	if v6 {
		current = &s.networkView.UDP6
	} else if view.Changes != 0 {
		s.mappingChanged = time.Now()
		for _, p := range s.peers {
			for name, l := range p.paths {
				if route.NetworkOf(name) == "udp4" && l.out == nil {
					l.changed.send()
				}
			}
		}
	}
	view.Changes += current.Changes
	*current = view
}

func (s *Session) watchTCPMappings(plan *network.Plan, v6 bool) {
	plan.Family(v6).WatchTCP(plan.Context, v6, publicTCP, func(m stunpool.Measurement) {
		s.mu.Lock()
		if s.plan.Load() != plan || plan.Context.Err() != nil {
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
			s.recordPortMapping(plan, &plan.TCP, m.View, m.Local, m.Latest)
		}
	})
}

func (s *Session) recordPortMapping(plan *network.Plan, mapping *network.PortMapping, view stun.MappingView, local, external netip.AddrPort) {
	if s.plan.Load() != plan || plan.Context.Err() != nil || view.Replies == 0 {
		return
	}
	if local.Addr().IsUnspecified() {
		local = netip.AddrPortFrom(s.mappingSource(plan), local.Port())
	}
	if mapping.Record(time.Now(), view, local, external) {
		s.wakeUnconnectedIPv4(plan)
	}
}

// A new gateway or port-preserving mapping can unblock an idle IPv4 path.
// Ignore measurements belonging to a previous network.
func (s *Session) wakeUnconnectedIPv4(plan *network.Plan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.plan.Load() != plan {
		return
	}
	for _, p := range s.peers {
		for name, l := range p.paths {
			n := route.NetworkOf(name)
			if (n == "udp4" || n == "tcp4") && l.out == nil {
				l.changed.send()
			}
		}
	}
}

// A wildcard socket does not identify an interface. With multiple possible
// addresses, leave selection to the actual socket's STUN exchange.
func (s *Session) mappingSource(plan *network.Plan) netip.Addr {
	if s.opts.iceNet != nil {
		return s.privateInterfaceIPv4()
	}
	return plan.Snapshot.PrivateSource()
}

// An injected network owns its interfaces. Never fall back to a host route.
func (s *Session) privateInterfaceIPv4() netip.Addr {
	ifaces, err := s.opts.iceNet.Interfaces()
	if err != nil {
		return netip.Addr{}
	}
	var source netip.Addr
	for _, iface := range ifaces {
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			prefix, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(prefix.IP.To4())
			if ok && ip.IsPrivate() {
				if source.IsValid() && source != ip {
					return netip.Addr{}
				}
				source = ip
			}
		}
	}
	return source
}
