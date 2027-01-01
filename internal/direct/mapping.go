package direct

import (
	"net"
	"time"

	"losute/internal/discovery"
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
	pool.WatchUDP(plan.ctx, monitor, func(view stun.MappingView) {
		s.recordObservation(plan, v6, view)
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
