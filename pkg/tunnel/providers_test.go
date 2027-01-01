package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProviderOrigins(t *testing.T) {
	for origin, want := range map[string]Provider{
		"https://1-demo.trycloudflare.com":                          ProviderCloudflared,
		"https://demo-8080.devtunnels.ms":                           ProviderDevTunnel,
		"https://demo-8080.euw-1.devtunnels.ms":                     ProviderDevTunnel,
		"https://" + strings.Repeat("s", 63) + ".trycloudflare.com": ProviderCloudflared,
	} {
		if got := PublicProvider(origin); got != want {
			t.Errorf("%q got %q, want %q", origin, got, want)
		}
	}
	for _, host := range []string{
		"test-.trycloudflare.com", "-test.devtunnels.ms", "a.b.trycloudflare.com",
		"test.1us.devtunnels.ms", "test.us-.devtunnels.ms", "a.b.c.devtunnels.ms",
		"test." + strings.Repeat("a", 26) + ".devtunnels.ms",
		strings.Repeat("a", 64) + ".trycloudflare.com", "a_1.devtunnels.ms",
		"demo.trycloudflare.com.evil.test", "a@b.devtunnels.ms", "例子.devtunnels.ms",
	} {
		if p := PublicProvider("https://" + host); p != "" {
			t.Errorf("accepted %q as %q", host, p)
		}
	}
}

func TestOpenProviders(t *testing.T) {
	url, wait, err := Open(t.Context(), ProviderLocal, 7777, nil)
	if err != nil || url != "http://127.0.0.1:7777" || wait != nil {
		t.Fatal(url, err)
	}
	for _, p := range []Provider{ProviderDevTunnel, "unknown"} {
		if _, _, err := Open(t.Context(), p, 7777, nil); err == nil {
			t.Fatalf("unexpected publication via %s", p)
		}
	}
}

// Explicitly opt in to a temporary public test endpoint. No room or
// dashboard is attached. The only response is an empty HTTP 204.
func TestQuickTunnelLive(t *testing.T) {
	if os.Getenv("LOSUTE_LIVE_QUICK") != "1" {
		t.Skip("requires internet")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	url, wait, err := Open(ctx, ProviderCloudflared, server.Listener.Addr().(*net.TCPAddr).Port, nil)
	defer func() {
		cancel()
		if wait != nil {
			_ = wait()
		}
	}()
	if err != nil {
		t.Fatal(err)
	}
	if PublicProvider(url) != ProviderCloudflared {
		t.Fatal("wrong domain")
	}
	t.Log("Quick Tunnel domain assigned and edge connected")
	seen := map[int]int{}
	networkErrors := map[string]int{}
	var handshake, connected, written atomic.Int32
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		TLSHandshakeStart: func() { handshake.Add(1) },
		GotConn:           func(httptrace.GotConnInfo) { connected.Add(1) },
		WroteRequest:      func(httptrace.WroteRequestInfo) { written.Add(1) },
	})
	for ctx.Err() == nil {
		req, _ := http.NewRequestWithContext(ctx, "POST", url+"/probe", nil)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		res, err := apiClient.Do(req)
		if err == nil {
			res.Body.Close()
			seen[res.StatusCode]++
			if res.StatusCode == 204 {
				return
			}
		} else {
			if errors.Is(err, io.EOF) {
				networkErrors["EOF"]++
			} else {
				networkErrors[fmt.Sprintf("%T", errors.Unwrap(err))]++
			}
		}
		time.Sleep(5 * time.Second)
	}
	t.Fatal("unreachable temporary tunnel", seen, networkErrors, "TLS starts, connections, requests", handshake.Load(), connected.Load(), written.Load())
}
