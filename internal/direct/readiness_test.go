package direct

import (
	"losute/pkg/tunnel"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSignalReadiness(t *testing.T) {
	serve := &hub{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Header.Get("Authorization") != "" || r.Header.Get("X-Tunnel-Skip-AntiPhishing-Page") != "true" {
			t.Error("unexpected probe")
		}
		serve.ServeHTTP(w, r)
	}))
	defer server.Close()
	if !signalReady(t.Context(), server.URL, tunnel.ProviderDevTunnel) {
		t.Fatal("failed health check")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer other.Close()
	if signalReady(t.Context(), other.URL, tunnel.ProviderCloudflared) {
		t.Fatal("unrelated service reported ready")
	}
}
