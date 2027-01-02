package direct

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/route"
)

func TestParallelOffers(t *testing.T) {
	offers := make(map[string]offer)
	for _, network := range []string{"udp4", "udp6", "tcp4", "tcp6"} {
		for _, suffix := range []string{"", route.ParallelSuffix} {
			name := network + suffix
			offers[name] = offer{Generation: 1, User: name, OpenTCP: network[:3] == "tcp"}
		}
	}
	got, ok := decodeOffers(encodeOffers(offers))
	if !ok || len(got) != route.MaxPaths {
		t.Fatal("lost channel offers")
	}
	for name, want := range offers {
		if got[name].User != name || got[name].OpenTCP != want.OpenTCP {
			t.Fatal(name, got[name])
		}
	}
	for _, name := range []string{"udp4#3", "tcp4#2#2", "udp4#1", "#2"} {
		if _, ok := decodeOffers(encodeOffers(map[string]offer{name: {Generation: 1}})); ok {
			t.Fatal("accepted invalid channel", name)
		}
	}
}

func TestParallelSockets(t *testing.T) {
	for _, tc := range []struct {
		name     string
		networks []ice.NetworkType
	}{
		{"UDP", []ice.NetworkType{ice.NetworkTypeUDP4}},
		{"TCP", []ice.NetworkType{ice.NetworkTypeTCP4}},
		{"mixed", []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := startNode(t, "", "sender", true, tc.networks...)
			b := startNode(t, a.Status().Code, "receiver", true, tc.networks...)
			up := func(p PeerView, count int) bool {
				if len(p.Paths) != count || len(p.ICE) != count {
					return false
				}
				for _, v := range p.Paths {
					if !v.Up || v.Stalled {
						return false
					}
				}
				return true
			}
			n := len(tc.networks)
			waitFor(t, func() bool { return up(a.remote(b), n) && up(b.remote(a), n) })
			checkDatagram(t, a, b, []byte("open application flow"))
			waitFor(t, func() bool { return up(a.remote(b), 2*n) && up(b.remote(a), 2*n) })
			// Each transfer is one complete IP packet on a distinct 5-tuple.
			// Confirm delivery on actual sockets, independent of path ranking.
			dst, src := b.endpoint(), a.endpoint()
			for port := range 24 {
				seg := udpSegment(bytes.Repeat([]byte{byte(port)}, 640))
				binary.BigEndian.PutUint16(seg[1:], uint16(40000+port))
				packet := dst.Build(make([]byte, roomMTU), src.IP[3], false, seg)
				a.device.tx <- packet
				b.expect(t, packet)
				time.Sleep(time.Millisecond)
			}
			waitFor(t, func() bool {
				for _, ch := range b.remote(a).ICE {
					if ch.ReceivedFrames == 0 {
						return false
					}
				}
				return true
			})
			for _, ch := range b.remote(a).ICE {
				t.Logf("%s received %d frames", ch.Network, ch.ReceivedFrames)
			}
			// Restart one real ICE generation. No other writer should restart.
			a.mu.Lock()
			peer := a.peers[b.id]
			name := tc.networks[0].String()
			base, extra := peer.paths[name], peer.paths[name+route.ParallelSuffix]
			separate := base.local.User != extra.local.User && base.out != extra.out
			before := extra.out
			gen := base.local.Generation + 1
			base.remote = offer{Generation: gen}
			base.changed.send()
			a.mu.Unlock()
			if !separate {
				t.Fatal("channels shared credentials or writers")
			}
			waitFor(t, func() bool {
				a.mu.Lock()
				defer a.mu.Unlock()
				return base.local.Generation >= gen && base.out != nil && base.sample.Up
			})
			a.mu.Lock()
			intact := extra.out == before && extra.sample.Up
			a.mu.Unlock()
			if !intact {
				t.Fatal("sibling restarted with the failed socket")
			}
			checkDatagram(t, a, b, []byte("after restart"))
		})
	}
}
