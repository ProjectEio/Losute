package direct

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

func TestSignalReadiness(t *testing.T) {
	serve := signaling.Endpoint{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected invitation request")
		}
		serve.ServeHTTP(w, r)
	}))
	defer server.Close()
	if signaling.Check(t.Context(), server.URL, tunnel.ProviderLocal).State != "ready" {
		t.Fatal("failed health check")
	}
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer other.Close()
	if signaling.Check(t.Context(), other.URL, tunnel.ProviderLocal).State != "protocol" {
		t.Fatal("unrelated service reported ready")
	}
}
