package netsim

import (
	"fmt"
	"net"
	"testing"
)

// Model the fast path under repeated internet outages. A directed link
// is down after NAT translation, so wall-clock timers cannot mask CPU cost.
func BenchmarkWorldOutage(b *testing.B) {
	for _, n := range []int{2, 50} {
		b.Run(fmt.Sprintf("%d-members", n), func(b *testing.B) {
			world := NewWorld(LinkProfile{Down: true})
			defer world.Close()
			conns := make([]*VirtualConn, n)
			targets := make([]net.Addr, n)
			for i := range conns {
				ip := net.IPv4(192, 0, 2, byte(i*5+1))
				conns[i] = world.AddNode(NATConfig{Type: NATs[i%len(NATs)], PublicIP: ip.String(), LocalPort: 5000 + i})
				targets[i] = &net.UDPAddr{IP: ip, Port: 5000 + i}
			}
			payload := make([]byte, 320)
			for i, conn := range conns {
				for j, dst := range targets {
					if i != j {
						_, _ = conn.WriteTo(payload, dst)
					}
				}
			}
			sent := 0
			for b.Loop() {
				src := sent % n
				dst := (src + 1 + (sent/n)%(n-1)) % n
				if _, err := conns[src].WriteTo(payload, targets[dst]); err != nil {
					b.Fatal(err)
				}
				sent++
			}
			if stats := world.Stats(); stats.DroppedByLinkDown != stats.Sent {
				b.Fatal(stats)
			}
		})
	}
}
