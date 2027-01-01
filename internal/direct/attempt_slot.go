package direct

import (
	"context"
	"sync"

	"losute/internal/network"
)

// Each path has one negotiation worker. Keep the cancel function only
// while blocking on a measurement or TCP handshake, never for transport.
func (s *Session) startSetup(p *peer, l *path, gen int) (*network.Plan, context.Context, func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	plan := s.plan.Load()
	ctx, cancel := plan.Setup(p.ctx)
	if s.obsolete(l, gen) {
		cancel()
		return plan, ctx, func() {}
	}
	l.stopSetup = cancel
	return plan, ctx, func() {
		cancel()
		s.mu.Lock()
		l.stopSetup = nil
		s.mu.Unlock()
	}
}

// These allocations protect setup, not the lifetime of a connected path.
// Cancellation, a newer generation or an interface change supersedes a queued
// request. There is no arbitrary queue timeout that can starve a larger room.
func (s *Session) acquireSlot(p *peer, l *path, gen int, slots chan struct{}) (func(), bool) {
	plan := s.plan.Load()
	for {
		s.mu.Lock()
		obsolete := s.obsolete(l, gen)
		s.mu.Unlock()
		if obsolete || p.ctx.Err() != nil || plan.Context.Err() != nil {
			return nil, false
		}
		select {
		case slots <- struct{}{}:
			release := sync.OnceFunc(func() { <-slots })
			if plan.Context.Err() != nil || p.ctx.Err() != nil || s.genSuperseded(l, gen) {
				release()
				return nil, false
			}
			return release, true
		case <-p.ctx.Done():
			return nil, false
		case <-plan.Context.Done():
			return nil, false
		case <-l.changed:
		}
	}
}

// Caller holds Session.mu. A new plan invalidates pending work only. An
// authenticated active path stays alive for as long as it passes probes.
func (s *Session) obsolete(l *path, gen int) bool {
	return l.remote.Generation > gen || l.local.Generation != gen || (l.plan != nil && l.plan != s.plan.Load())
}

func (s *Session) markRetry(l *path, gen int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.obsolete(l, gen) {
		l.ice.State = "paired-retry"
	}
}
