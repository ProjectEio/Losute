package netsim

import (
	"slices"
	"testing"
)

func TestNATExitPool(t *testing.T) {
	for _, tc := range []struct {
		name             string
		kind             NATType
		configured, want []string
	}{
		{"generated", NATRainbow, nil, []string{"192.0.2.20", "192.0.2.21", "192.0.2.22", "192.0.2.23"}},
		{"explicit", NATRainbow, []string{"192.0.2.7", "bad", "::1", "192.0.2.2"}, []string{"192.0.2.7", "192.0.2.2"}},
		{"no usable exits", NATRainbow, []string{"::1"}, nil},
		{"single exit", NATFullCone, []string{"192.0.2.7"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := NATConfig{Type: tc.kind, PublicIP: "192.0.2.20", PublicIPPool: tc.configured}
			router := newNATRouter(cfg, 1)
			var got []string
			for _, ip := range router.pubPool {
				got = append(got, ip.String())
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("exit pool %v, want %v", got, tc.want)
			}
		})
	}
}
