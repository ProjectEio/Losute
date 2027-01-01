package direct

import (
	"context"
	"net/http"
	"time"

	"losute/pkg/tunnel"
)

// A published hostname can take time to propagate. Probe only the
// provider URL, never a guest-provided invitation or secret.
func (s *Session) checkPublicSignal(parent context.Context, base string, provider tunnel.Provider) {
	s.publicSignal = ""
	if provider == tunnel.ProviderLocal {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 100*time.Second)
	s.publicSignal = "checking"
	s.workers.Go(func() {
		defer cancel()
		status := "unverified"
		for delay := time.Second; ctx.Err() == nil; delay = min(10*time.Second, delay*2) {
			if signalReady(ctx, base, provider) {
				status = "ready"
				break
			}
			select {
			case <-ctx.Done():
			case <-time.After(delay):
			}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if parent.Err() == nil {
			s.publicSignal = status
		}
	})
}

func signalReady(ctx context.Context, base string, provider tunnel.Provider) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, base+invitePath, nil)
	if err != nil {
		return false
	}
	if provider == tunnel.ProviderDevTunnel {
		req.Header.Set("X-Tunnel-Skip-AntiPhishing-Page", "true")
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusNoContent && res.Header.Get("X-Losute-ICE") == signalVersion
}
