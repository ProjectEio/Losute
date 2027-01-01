package tunnel

import (
	"strings"
	"testing"
)

func TestProviderOrigins(t *testing.T) {
	for origin, want := range map[string]Provider{
		"https://demo-8080.devtunnels.ms":                            ProviderDevTunnel,
		"https://demo-8080.euw-1.devtunnels.ms":                      ProviderDevTunnel,
		"https://" + strings.Repeat("s", 63) + ".devtunnels.ms":      ProviderDevTunnel,
		"https://losute-demo-2030.use.devtunnels.ms":                 ProviderDevTunnel,
	} {
		if got := PublicProvider(origin); got != want {
			t.Errorf("%q got %q, want %q", origin, got, want)
		}
	}
	for _, host := range []string{
		"1-demo.trycloudflare.com", "test-.trycloudflare.com", "-test.devtunnels.ms",
		"test.1us.devtunnels.ms", "test.us-.devtunnels.ms", "a.b.c.devtunnels.ms",
		"test." + strings.Repeat("a", 26) + ".devtunnels.ms",
		strings.Repeat("a", 64) + ".devtunnels.ms", "a_1.devtunnels.ms",
		"demo.devtunnels.ms.evil.test", "a@b.devtunnels.ms", "例子.devtunnels.ms",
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
	for _, p := range []Provider{ProviderDevTunnel, "cloudflared", "unknown"} {
		if _, _, err := Open(t.Context(), p, 7777, nil); err == nil {
			t.Fatalf("unexpected publication via %s", p)
		}
	}
}
