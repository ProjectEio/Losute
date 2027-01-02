package direct

import (
	"iter"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/route"
)

// The room lock serializes channel creation, publication and admission.
// Each channel has a separate ICE agent, port, generation and writer.
func (s *Session) startPath(p *peer, n ice.NetworkType, name string) *path {
	l := &path{sample: route.Sample{Name: name}, changed: make(notice, 1), ice: ICEView{Network: name, State: "gathering"}}
	p.paths[name] = l
	if p.networks&transportBit(n) == 0 {
		l.ice.State = "unsupported"
		return l
	}
	s.workers.Go(func() { s.maintain(p, l, n) })
	return l
}

// Control-only neighbors keep the base sockets. When application traffic
// needs more writers, expand only transports already proven to work.
func (s *Session) enableParallel(p *peer) {
	p.parallel = true
	for _, n := range s.opts.Networks {
		if base := p.paths[n.String()]; base != nil && base.out != nil {
			s.ensureCompanion(p, n, base)
		}
	}
}

func (s *Session) ensureCompanion(p *peer, n ice.NetworkType, base *path) {
	if len(base.extras) == 0 {
		s.addChannel(p, n, base)
	}
}

func (s *Session) addChannel(p *peer, n ice.NetworkType, base *path) {
	name := route.ChannelName(n.String(), len(base.extras)+2)
	base.extras = append(base.extras, s.startPath(p, n, name))
}

// A cumulative update may skip several generations. Only create a worker
// for a valid next offer, never fill holes from a peer-provided suffix.
func (s *Session) acceptParallel(p *peer, offers map[string]offer) {
	for _, n := range s.opts.Networks {
		base := p.paths[n.String()]
		if base == nil || p.networks&transportBit(n) == 0 {
			continue
		}
		for i := len(base.extras) + 2; i <= route.MaxChannels; i++ {
			if !offers[route.ChannelName(n.String(), i)].advances(offer{}) {
				break
			}
			s.addChannel(p, n, base)
			p.parallel = true
		}
	}
}

// Evaluate once per base feedback report, never in the packet send loop.
// An in-flight sibling is counted in width but cannot pass the live-path
// check, so both peers can request the next socket without overshooting.
func (s *Session) scaleChannels(p *peer, base *path, now time.Time) {
	if len(base.extras) == 0 || now.Sub(p.lastSend) >= idleAfter || s.guard.Active(now) || p.ctx.Err() != nil {
		return
	}
	if !p.pacer.ExpandChannels(p.Plan, base.ice.Network, 1+len(base.extras), now) {
		return
	}
	for _, n := range s.opts.Networks {
		if n.String() == base.ice.Network {
			s.addChannel(p, n, base)
			return
		}
	}
}

// Keep base channels first and siblings in a deterministic order regardless
// of asynchronous ICE completion or offer map order.
func (s *Session) peerPaths(p *peer) iter.Seq2[ice.NetworkType, *path] {
	return func(yield func(ice.NetworkType, *path) bool) {
		for _, n := range s.opts.Networks {
			if base := p.paths[n.String()]; base != nil && !yield(n, base) {
				return
			}
		}
		if !p.parallel {
			return
		}
		for _, n := range s.opts.Networks {
			if base := p.paths[n.String()]; base != nil {
				for _, l := range base.extras {
					if !yield(n, l) {
						return
					}
				}
			}
		}
	}
}
