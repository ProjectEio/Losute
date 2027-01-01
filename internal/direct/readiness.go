package direct

import (
	"context"

	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

// The caller holds Session.mu while installing a newly opened invitation.
func (s *Session) checkPublicSignal(ctx context.Context, base string, provider tunnel.Provider) {
	s.publicSignal, s.signalHTTP = "", 0
	if provider == tunnel.ProviderLocal {
		return
	}
	s.publicSignal = "checking"
	s.workers.Go(func() {
		signaling.Watch(ctx, base, provider, func(result signaling.Result) {
			s.mu.Lock()
			defer s.mu.Unlock()
			if ctx.Err() == nil {
				s.publicSignal, s.signalHTTP = result.State, result.HTTP
			}
		})
	})
}
