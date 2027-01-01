package stun

import (
	"testing"

	pion "github.com/pion/stun/v4"
)

func TestDefaultSTUNServerCatalogs(t *testing.T) {
	checkList := func(name string, list []string, minCount int) {
		t.Helper()
		if len(list) < minCount {
			t.Fatalf("%s too small: got %d, want >= %d", name, len(list), minCount)
		}
		seen := make(map[string]bool, len(list))
		for _, raw := range list {
			u, err := pion.ParseURI(raw)
			if err != nil {
				t.Fatalf("%s invalid URI %q: %v", name, raw, err)
			}
			if u.Scheme != pion.SchemeTypeSTUN {
				t.Fatalf("%s non-stun scheme in %q", name, raw)
			}
			if u.Host == "" || u.Port < 1 || u.Port > 65535 {
				t.Fatalf("%s invalid host/port in %q", name, raw)
			}
			if seen[u.String()] {
				t.Fatalf("%s duplicate entry %q", name, raw)
			}
			seen[u.String()] = true
		}
	}

	checkList("DefaultUDPServers", DefaultUDPServers, 200)
	checkList("DefaultTCPServers", DefaultTCPServers, 80)

	if DefaultUDPServers[0] == DefaultTCPServers[0] {
		t.Fatalf("primary UDP and TCP STUN defaults should be distinct: %q", DefaultUDPServers[0])
	}
}
