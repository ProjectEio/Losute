package desktop

import "testing"

func TestHTTPSProxy(t *testing.T) {
	for raw, want := range map[string]string{
		"127.0.0.1:7890": "http://127.0.0.1:7890",
		"http=localhost:3000;https=localhost:3001;socks=localhost:3002": "http://localhost:3001",
		"HTTPS=https://example.org:443":                                 "https://example.org:443",
		"http=localhost:3000":                                           "",
		"socks5://[::1]:1080":                                           "socks5://[::1]:1080",
		"http://user:password@localhost:8080":                           "",
		"https://example.org/proxy.pac":                                 "",
		"file://localhost":                                              "",
		"localhost:invalid":                                             "",
		"":                                                              "",
	} {
		if got := httpsProxy(raw); got != want {
			t.Errorf("proxy %q returned %q, want %q", raw, got, want)
		}
	}
}
