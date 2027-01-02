package direct

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// Compare the cost bound against exhaustive ranking while jitter shifts
// the current hop and both winner and runner-up can change in each pass.
func TestMeshRankingMatchesExhaustive(t *testing.T) {
	rng := rand.New(rand.NewPCG(127, 53))
	at := time.Unix(100, 0)
	s, links := benchmarkRoom(50, true, at)
	self := s.lan.prefix[3]
	for round := range 64 {
		rng.Shuffle(len(links), func(i, j int) { links[i], links[j] = links[j], links[i] })
		var all [256]routePair
		var update routeUpdate
		for _, p := range links {
			link := relaySource{via: p, first: route.Leg{Cost: 10 + float64(rng.IntN(8))}, penalty: rng.Float64() * route.HopHysteresis}
			for i := range p.advert.paths {
				v := &p.advert.paths[i]
				v.Cost = 8 + rng.Float64()*12
				want := link.path(self, v, link.first.Through(v.Leg))
				all[v.dst.slot].add(want, v.dst.ViaID)
			}
			update.learn(&link, self)
		}
		for _, p := range links {
			if got, want := p.candidates, all[p.slot]; got != want {
				t.Fatalf("round %d destination %d got %+v, exhaustive %+v", round, p.slot, got, want)
			}
			p.ViaID = p.candidates.best.Via
			p.candidates = routePair{}
		}
	}
}

func TestMeshBroadcastSlotMask(t *testing.T) {
	var tree broadcastTree
	tree.add(254, 1)
	tree.add(128, 254)
	tree.add(9, 128)
	raw := tree.encode(nil)
	for n := range raw {
		var partial broadcastTree
		if partial.decode(raw[:n], 1, 9, 128) != nil {
			t.Fatalf("accepted truncated tree of %d bytes", n)
		}
	}
	for _, slot := range []byte{0, 1, 255} {
		invalid := bytes.Clone(raw)
		(*wire.Slots)(invalid).Add(slot)
		var partial broadcastTree
		if partial.decode(append(invalid, 9), 1, 9, 128) != nil {
			t.Fatal("accepted reserved slot or origin", slot)
		}
	}
	var full broadcastTree
	data := full.decode(append(raw, appText, 'x'), 1, 9, 128)
	if full != tree || !bytes.Equal(data, []byte{appText, 'x'}) {
		t.Fatal("member order or payload changed")
	}
}

func TestMeshBroadcastMixedLeaves(t *testing.T) {
	// A sends a direct envelope to B and a forwarding envelope to C.
	// D and E receive their leaf envelopes after A's buffers are gone.
	rooms := routedRoom(t, [][3]int{{0, 1, 6}, {0, 2, 5}, {2, 3, 7}, {2, 4, 3}})
	a, b, c := rooms[0], rooms[1], rooms[2]
	want := bytes.Repeat([]byte{0x86}, route.MaxPayload)
	want[0] = appSegment
	packet := bytes.Clone(want)
	if err := a.broadcast(packet); err != nil {
		t.Fatal(err)
	}
	clear(packet)
	check := func(from, to *Session) {
		t.Helper()
		origin, data := to.unpackGroup(to.peers[from.id], drainLink(t, from, to), time.Now())
		if origin != to.peers[a.id] || !bytes.Equal(data, want) {
			t.Fatalf("lost broadcast on %s -> %s", from.opts.Name, to.opts.Name)
		}
	}
	check(a, b)
	check(a, c)
	check(c, rooms[3])
	check(c, rooms[4])
	if a.lan.view.Copies != 2 || a.lan.view.Saved != 2 || c.lan.view.Fanout != 2 {
		t.Fatal("incorrect broadcast accounting", a.lan.view, c.lan.view)
	}
}

// A room with three reachable neighbors and the rest behind them. Slots
// intentionally span the entire subnet, even in a two-member room.
func benchmarkRoom(n int, dense bool, at time.Time) (*Session, []*peer) {
	s := &Session{peers: make(map[string]*peer, n-1)}
	s.lan.prefix[3] = maxMembers
	peers := make([]*peer, n-1)
	for i := range peers {
		slot := byte(1 + (37*i)%(maxMembers-1))
		p := &peer{slot: slot, PeerView: PeerView{ID: fmt.Sprintf("%016x", i+1)}}
		s.peers[p.ID], s.lan.bySlot[slot], peers[i] = p, p, p
	}
	links := peers[:min(len(peers), 3)]
	if dense {
		links = peers
	}
	for i, p := range links {
		sample := route.Sample{Name: "udp4", Up: true, RTT: float64(10 + i%5)}
		p.Plan = route.Plan{Primary: sample.Name, K: 1, Paths: []route.Sample{sample}}
		p.paths = map[string]*path{"udp4": {out: make(chan route.Packet, 4)}}
		tree := new(route.Tree)
		for j, dst := range peers {
			if p == dst || (!dense && j < len(links)) {
				continue
			}
			rtt := float64(10 + (i*11+j*19)%31)
			tree[dst.slot] = route.Branch{Leg: route.Leg{Cost: rtt, RTT: rtt}}
		}
		p.advert = announcement{at: at, tableAt: at, tableSeq: 1, tree: tree}
		s.expandTable(p)
	}
	s.reroute(at)
	return s, links
}

func BenchmarkMeshRouting(b *testing.B) {
	for _, n := range []int{2, 10, 25, 50} {
		name := fmt.Sprint(n)
		b.Run("route/"+name, func(b *testing.B) {
			at := time.Unix(100, 0)
			s, links := benchmarkRoom(n, false, at)
			p := links[0]
			b.ReportAllocs()
			for b.Loop() {
				p.Plan.Paths[0].RTT = 50 - p.Plan.Paths[0].RTT
				s.reroute(at)
			}
		})
		if n > 2 {
			b.Run("dense/"+name, func(b *testing.B) {
				at := time.Unix(100, 0)
				s, _ := benchmarkRoom(n, true, at)
				b.ReportAllocs()
				for b.Loop() {
					s.reroute(at)
				}
			})
			b.Run("expand/"+name, func(b *testing.B) {
				s, links := benchmarkRoom(n, false, time.Unix(100, 0))
				p := links[0]
				b.ReportAllocs()
				for b.Loop() {
					s.expandTable(p)
				}
				if len(p.advert.paths) != n-1-len(links) {
					b.Fatal("stale expansion")
				}
			})
		}
		b.Run("broadcast/"+name, func(b *testing.B) {
			// Keep routing stable. Reset only admission budgets and drain the
			// in-memory writers so the benchmark never times rejected packets.
			s, links := benchmarkRoom(n, false, time.Now().Add(time.Hour))
			data := make([]byte, 768)
			data[0] = appSegment
			b.ReportAllocs()
			for b.Loop() {
				s.lan.outgoing = stormGuard{}
				if err := s.broadcast(data); err != nil {
					b.Fatal(err)
				}
				for _, p := range links {
					p.pacer = route.Pacer{}
					out := p.paths["udp4"].out
					if len(out) != 1 {
						b.Fatal("missing branch", p.slot)
					}
					<-out
				}
			}
		})
	}
}
