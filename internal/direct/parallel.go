package direct

import (
	"iter"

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

// Control-only neighbors keep the base sockets. Once an application flow
// needs this hop, expand only transports already proven to work.
func (s *Session) enableParallel(p *peer) {
	p.parallel = true
	for _, n := range s.opts.Networks {
		if base := p.paths[n.String()]; base != nil && base.out != nil {
			s.startParallel(p, n)
		}
	}
}

func (s *Session) startParallel(p *peer, n ice.NetworkType) *path {
	name := n.String() + route.ParallelSuffix
	if l := p.paths[name]; l != nil {
		return l
	}
	return s.startPath(p, n, name)
}

// A one-way sender may publish its second channel before the corresponding
// local base writer comes up. Match that offer once, even during a restart.
func (s *Session) acceptParallel(p *peer, name string) *path {
	for _, n := range s.opts.Networks {
		if name == n.String()+route.ParallelSuffix && p.networks&transportBit(n) != 0 {
			if !p.parallel {
				s.enableParallel(p)
			}
			return s.startParallel(p, n)
		}
	}
	return nil
}

// Keep the selector's tie order and status stable across asynchronous
// completions. Base channels precede their companions.
func (s *Session) peerPaths(p *peer) iter.Seq2[ice.NetworkType, *path] {
	return func(yield func(ice.NetworkType, *path) bool) {
		for _, suffix := range [...]string{"", route.ParallelSuffix} {
			if suffix != "" && !p.parallel {
				return
			}
			for _, n := range s.opts.Networks {
				if l := p.paths[n.String()+suffix]; l != nil && !yield(n, l) {
					return
				}
			}
		}
	}
}
