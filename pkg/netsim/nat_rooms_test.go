package netsim

import (
	"fmt"
	"math/rand"
	"net/netip"
	"slices"
	"testing"
	"time"
)

// The same subscriber can have a port-restricted home gateway followed by
// a carrier gateway. A new subscriber mapping invalidates the old outer flow.
type roomAccess struct {
	home, gateway         *natRouter
	subscriber, reflected netip.AddrPort
	uplink                *linkState
}

func mixedAccess(i int, seed int64) roomAccess {
	kind := NATs[i%len(NATs)]
	cfg := NATConfig{
		Type: kind, PublicIP: fmt.Sprintf("192.0.2.%d", 1+i*5), LocalPort: 4000 + i,
		MappingTTL: 500 * time.Millisecond, PortDelta: 1 + i%7,
	}
	node := roomAccess{gateway: newNATRouter(cfg, seed), uplink: newLinkState(LinkProfile{}, seed+100)}
	node.uplink.startTime = time.Unix(0, 0)
	if kind != NATOpen && i%2 == 0 {
		cfg.Type = NATPortRestrictedCone
		cfg.PublicIP = fmt.Sprintf("100.64.0.%d", i+1)
		cfg.MappingTTL = 350 * time.Millisecond
		node.home = newNATRouter(cfg, seed+200)
	}
	return node
}

func (a *roomAccess) send(dst netip.AddrPort, at time.Time) netip.AddrPort {
	if a.home != nil {
		current := a.home.outboundAt(dst, at)
		if a.subscriber.IsValid() && current != a.subscriber {
			a.gateway.ForceRebind()
		}
		a.subscriber = current
	}
	return a.gateway.outboundAt(dst, at)
}

func (a *roomAccess) accept(src, dst netip.AddrPort, at time.Time) bool {
	return a.gateway.acceptAt(src, dst, at) && (a.home == nil || a.home.acceptAt(src, a.subscriber, at))
}

type roomArrival struct {
	from, to     int
	source, dest netip.AddrPort
	at           time.Time
}

type roomTrace struct {
	sends, delivered, dropped, rejected, expired, rebound, disconnected int
}

func (r *roomTrace) deliver(nodes []roomAccess, events []roomArrival) []bool {
	admitted := make([]bool, len(nodes)*len(nodes))
	slices.SortStableFunc(events, func(a, b roomArrival) int { return a.at.Compare(b.at) })
	for _, e := range events {
		if nodes[e.to].accept(e.source, e.dest, e.at) {
			r.delivered++
			admitted[e.from*len(nodes)+e.to] = true
		} else {
			r.rejected++
		}
	}
	return admitted
}

func (r *roomTrace) bind(t *testing.T, nodes []roomAccess, now time.Time, impaired bool, rng *rand.Rand) {
	t.Helper()
	server := netip.MustParseAddrPort("198.51.100.1:3478")
	for i := range nodes {
		a := &nodes[i]
		a.gateway.setDown(false)
		if a.reflected.IsValid() && a.gateway.cfg.Type != NATOpen {
			if a.accept(server, a.reflected, now) {
				t.Fatalf("n=%d turn=%d member=%d accepted expired mapping", len(nodes), now.Unix(), i)
			}
			r.expired++
		}
		a.reflected = a.send(server, now)
		if !a.accept(server, a.reflected, now) {
			t.Fatalf("n=%d turn=%d member=%d failed binding", len(nodes), now.Unix(), i)
		}
		profile := LinkProfile{BaseDelay: 12 * ms}
		if impaired {
			profile = LinkProfile{
				BaseDelay: time.Duration(10+rng.Intn(140)) * ms, Jitter: 220 * ms,
				WaveAmp: 95 * ms, WavePeriod: 1380 * ms, RandomLoss: .14,
				BurstEnterProb: .09, BurstStayProb: .7, ReorderProb: .3,
				SpikeProb: .12, SpikeDelay: 400 * ms, BandwidthBps: float64(25000 + rng.Intn(200000)),
			}
		}
		a.uplink.setProfile(profile)
	}

}

func (r *roomTrace) transmit(nodes []roomAccess, events []roomArrival, now time.Time) []roomArrival {
	events = events[:0]
	for i := range nodes {
		for j := range nodes {
			if i == j {
				continue
			}
			r.sends++
			dst := nodes[j].reflected
			src := nodes[i].send(dst, now)
			out := nodes[i].uplink.evaluateAt(320, true, now)
			if out.dropped {
				r.dropped++
				continue
			}
			events = append(events, roomArrival{i, j, src, dst, now.Add(out.delay)})
		}
	}

	return events
}

// Every member sends one packet to each other member's observed endpoint.
// This measures NAT admission, not the traversal rate of a live session.
// All nodes transmit first so inbound checks see simultaneous openings.
func runNATRoom(t *testing.T, n int, seed int64) roomTrace {
	t.Helper()

	rng := rand.New(rand.NewSource(seed))
	nodes := make([]roomAccess, n)
	for i := range nodes {
		nodes[i] = mixedAccess(i, seed+int64(i))
	}
	events := make([]roomArrival, 0, n*(n-1))
	var result roomTrace
	var baseline []bool
	const last = 6
	for turn := 0; turn <= last; turn++ {
		now := time.Unix(int64(turn), 0)
		impaired := turn > 0 && turn < last
		result.bind(t, nodes, now, impaired, rng)
		events = result.transmit(nodes, events, now)
		// Change the live binding while packets are in flight.
		if impaired {
			for i := range nodes {
				switch rng.Intn(6) {
				case 0:
					nodes[i].gateway.setDown(true)
					result.disconnected++
				case 1:
					nodes[i].gateway.ForceRebind()
					result.rebound++
				}
			}
		}
		admitted := result.deliver(nodes, events)
		switch turn {
		case 0:
			baseline = admitted
			for i := 1; i < n; i++ {
				if !baseline[i*n] {
					t.Fatalf("n=%d member=%d cannot reach open member", n, i)
				}
			}
		case last:
			if !slices.Equal(admitted, baseline) {
				t.Fatalf("n=%d direct reachability did not recover", n)
			}
		}
	}
	return result
}

func TestMixedNATRooms(t *testing.T) {
	var total roomTrace
	for n := 2; n <= 50; n++ {
		seed := int64(9200 + n)
		s := runNATRoom(t, n, seed)
		if s.sends != s.delivered+s.dropped+s.rejected || s.expired == 0 {
			t.Fatalf("n=%d inconsistent accounting %+v", n, s)
		}
		if n == 50 && runNATRoom(t, n, seed) != s {
			t.Fatal("50-member trace changed on replay")
		}
		total.sends += s.sends
		total.delivered += s.delivered
		total.dropped += s.dropped
		total.rejected += s.rejected
		total.expired += s.expired
		total.rebound += s.rebound
		total.disconnected += s.disconnected
	}
	if total.dropped == 0 || total.rejected == 0 || total.disconnected == 0 || total.rebound == 0 {
		t.Fatal("missing impairments", total)
	}
	t.Logf("2-50 member virtual NAT admission %+v", total)
}
