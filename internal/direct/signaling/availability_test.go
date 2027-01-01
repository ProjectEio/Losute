package signaling

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"losute/pkg/tunnel"
)

func TestWatchRecoversAfterTemporaryNotFound(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead || r.URL.Path != Path || r.Header.Get("Authorization") != "" {
			t.Error("unexpected invitation request")
		}
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("X-Losute-ICE", Version)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var got []Result
	Watch(ctx, server.URL, tunnel.ProviderLocal, func(r Result) { got = append(got, r) })
	if len(got) != 2 || got[0] != (Result{State: "http-error", HTTP: 404}) || got[1].State != "ready" {
		t.Fatal(got)
	}
}

func TestWatchStopsWhenInvitationCloses(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	Watch(ctx, "http://127.0.0.1", tunnel.ProviderLocal, func(Result) { t.Fatal("published after cancellation") })
}
