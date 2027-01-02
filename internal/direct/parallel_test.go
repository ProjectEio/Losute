package direct

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
	"losute/pkg/route"
)

func TestParallelOffers(t *testing.T) {
	offers := make(map[string]offer)
	for _, network := range []string{"udp4", "udp6", "tcp4", "tcp6"} {
		for i := 1; i <= route.MaxChannels; i++ {
			name := route.ChannelName(network, i)
			o := offer{Generation: 1, User: name, Password: strings.Repeat("p", 256), OpenTCP: network[:3] == "tcp"}
			for j := range maxCandidates {
				raw := strings.Repeat("a", 127) + string(rune('a'+j))
				if !o.addCandidate(name, raw) {
					break
				}
			}
			offers[name] = o
		}
	}
	raw := encodeOffers(offers)
	if len(raw)+16 > directory.MaxLetter {
		t.Fatal("exceeded sealed offer budget", len(raw))
	}
	got, ok := decodeOffers(raw)
	if !ok || len(got) != route.MaxPaths {
		t.Fatal("lost channel offers")
	}
	for name, want := range offers {
		if len(got[name].Candidates) == 0 || len(got[name].Candidates) != len(want.Candidates) || got[name].User != name || got[name].OpenTCP != want.OpenTCP {
			t.Fatal(name, got[name])
		}
	}
	for _, name := range []string{route.ChannelName("udp4", route.MaxChannels+1), "udp4#02", "udp4#+2", "tcp6#", "tcp4#0", "udp6#-3", "tcp4#2#2", "udp4#1", "#2"} {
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
			if n > 1 {
				// The initial flow already has a second transport. Overlap
				// two different application flows to request more sockets.
				for port := range 2 {
					seg := udpSegment([]byte("second application flow"))
					binary.BigEndian.PutUint16(seg[1:], uint16(41000+port))
					a.device.tx <- b.endpoint().Build(make([]byte, roomMTU), a.endpoint().IP[3], false, seg)
				}
				for range 2 {
					select {
					case <-b.device.rx:
					case <-time.After(3 * time.Second):
						t.Fatal("application packet lost")
					}
				}
			}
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
			base, extra := peer.paths[name], peer.paths[route.ChannelName(name, 2)]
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

// Keep the very same flows open throughout. A successful expansion must
// redistribute established traffic, not just accept new connections.
func TestParallelExpansion(t *testing.T) {
	for _, n := range []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4} {
		t.Run(n.String(), func(t *testing.T) {
			a := startNode(t, "", "sender", true, n)
			b := startNode(t, a.Status().Code, "receiver", true, n)
			waitFor(t, func() bool { return a.remote(b).Plan.Primary != "" && b.remote(a).Plan.Primary != "" })
			dst, src := b.endpoint(), a.endpoint()
			var packets [][]byte
			for port := range route.MaxChannels {
				seg := udpSegment(bytes.Repeat([]byte{byte(port)}, 960))
				binary.BigEndian.PutUint16(seg[1:], uint16(40100+port))
				packets = append(packets, dst.Build(make([]byte, roomMTU), src.IP[3], false, seg))
			}
			tick := time.NewTicker(5 * time.Millisecond)
			defer tick.Stop()
			check := time.NewTicker(route.ReportInterval)
			defer check.Stop()
			var since time.Time
			var first []ICEView
			timeout := time.NewTimer(18 * time.Second)
			defer timeout.Stop()
			for {
				select {
				case <-tick.C:
					for _, packet := range packets {
						select {
						case a.device.tx <- packet:
						default:
						}
					}
				case <-b.device.rx:
				case <-check.C:
					p := b.remote(a)
					if len(p.ICE) > len(packets) {
						t.Fatal("more writers than active flows", len(p.ICE))
					}
					if len(p.ICE) == len(packets) {
						ready := true
						for _, c := range p.ICE {
							ready = ready && c.ReceivedFrames > 0
						}
						if !ready {
							continue
						}
						if since.IsZero() {
							since, first = time.Now(), p.ICE
							continue
						}
						if time.Since(since) >= time.Second {
							for i, c := range p.ICE {
								if c.Network != first[i].Network || c.ReceivedFrames <= first[i].ReceivedFrames {
									t.Fatalf("idle writer %s after expansion", c.Network)
								}
								t.Logf("%s received %d frames", c.Network, c.ReceivedFrames)
							}
							return
						}
					}
				case <-timeout.C:
					t.Fatalf("expansion stalled: %+v", a.remote(b).Paths)
				}
			}
		})
	}
}
