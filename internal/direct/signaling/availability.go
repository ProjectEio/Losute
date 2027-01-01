package signaling

import (
	"context"
	"net/http"
	"time"

	"losute/pkg/tunnel"
)

// Result contains only facts the local dashboard can display. A provider's
// success page cannot establish that a Losute listener received the request.
type Result struct {
	State string
	HTTP  int
}

func Check(ctx context.Context, base string, provider tunnel.Provider) Result {
	req, err := request(ctx, base, provider, http.MethodHead, nil)
	if err != nil {
		return Result{State: "invalid"}
	}
	res, err := client.Do(req)
	if err != nil {
		return Result{State: failure(err)}
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return Result{State: "http-error", HTTP: res.StatusCode}
	}
	if res.Header.Get("X-Losute-ICE") != Version {
		return Result{State: "protocol"}
	}
	return Result{State: "ready"}
}

// Retry until the provider routes to this listener or the invitation is
// closed. A temporary 404 during provisioning must not freeze the UI.
func Watch(ctx context.Context, base string, provider tunnel.Provider, publish func(Result)) {
	for delay := time.Second; ctx.Err() == nil; delay = min(time.Minute, delay*2) {
		result := Check(ctx, base, provider)
		if ctx.Err() != nil {
			return
		}
		publish(result)
		if result.State == "ready" || result.State == "invalid" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
