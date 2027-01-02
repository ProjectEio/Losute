package direct

import (
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const topologySize = 32

type testTopology [topologySize + 1]*Session
type testLinks [topologySize + 1][topologySize + 1]route.Plan

func newTopology(rng *rand.Rand) (testTopology, testLinks) {
	const n = topologySize
	var rooms testTopology
	for i := 1; i <= n; i++ {
		s := &Session{id: fmt.Sprint(i), peers: map[string]*peer{}}
		s.lan.prefix[3] = byte(i)
		for j := 1; j <= n; j++ {
			if i == j {
				continue
			}
			id := fmt.Sprint(j)
			p := &peer{slot: byte(j), PeerView: PeerView{ID: id}}
			s.peers[id], s.lan.bySlot[j] = p, p
		}
		rooms[i] = s
	}
	var links testLinks
	for a := 1; a <= n; a++ {
		for b := a + 1; b <= n; b++ {
			cross := a <= n/2 && b > n/2
			if cross && !(a == 1 && b == n || a == n/2 && b == n/2+1) {
				continue
			}
			if !cross && b > a+1 && rng.IntN(9) != 0 {
				continue
			}
			for _, pair := range [][2]int{{a, b}, {b, a}} {
				name := route.Transport(rng.IntN(4)).String()
				sample := route.Sample{Name: name, Up: true, RTT: float64(1 + rng.IntN(180)), Jitter: float64(rng.IntN(22))}
				links[pair[0]][pair[1]] = route.Plan{Primary: name, K: 1, Paths: []route.Sample{sample}}
			}
		}
	}
	return rooms, links
}

type testUpdate struct {
	to, from int
	frame    []byte
}

type reportQueue struct {
	pending                   [5][]testUpdate
	rng                       *rand.Rand
	lost, duplicates, changes int
}

func (q *reportQueue) enqueue(u testUpdate, step int, noisy bool) {
	if u.frame[8]&wire.TableDelta != 0 {
		q.changes++
	}
	if noisy && q.rng.IntN(5) == 0 {
		q.lost++
		return
	}
	d := 0
	if noisy {
		d = q.rng.IntN(len(q.pending))
	}
	ix := (step + d) % len(q.pending)
	q.pending[ix] = append(q.pending[ix], u)
	if noisy && q.rng.IntN(8) == 0 {
		q.duplicates++
		ix = (ix + 1) % len(q.pending)
		q.pending[ix] = append(q.pending[ix], u)
	}
}

func (q *reportQueue) tick(rooms *testTopology, step int, now time.Time) {
	for i := 1; i <= topologySize; i++ {
		s := rooms[i]
		s.reroute(now)
		for j, p := range &s.lan.bySlot {
			if p == nil || p.Plan.Primary == "" {
				continue
			}
			q.enqueue(testUpdate{j, i, s.appendLinks(nil, p, now)}, step, step < 24)
		}
	}
	ix := step % len(q.pending)
	for _, u := range q.pending[ix] {
		s := rooms[u.to]
		s.readLinks(s.lan.bySlot[u.from], u.frame, now)
	}
	q.pending[ix] = q.pending[ix][:0]
}

func (rooms *testTopology) verifyPath(t *testing.T, src, dst byte, path forwardingPath) {
	t.Helper()
	if path.Via == "" {
		return
	}
	var seen wire.Slots
	from := src
	seen.Add(from)
	for k := 0; k <= len(path.hops); k++ {
		next := dst
		if k < len(path.hops) {
			next = path.hops[k]
		}
		if seen.Has(next) || rooms[from].lan.bySlot[next].Plan.Primary == "" {
			t.Fatalf("stale or cyclic path %d -> %v -> %d", src, []byte(path.hops), dst)
		}
		seen.Add(next)
		from = next
	}
}

// Drive the real advertisement and withdrawal codec over two meshes joined
// by a pair of bridges. Every direction has its own transport and cost.
// Drop, reorder and duplicate incremental reports before letting them settle.
func TestConvergenceAcrossPartitions(t *testing.T) {
	const n = topologySize
	q := reportQueue{rng: rand.New(rand.NewPCG(371, 833))}
	rooms, links := newTopology(q.rng)
	now := time.Unix(2000, 0)
	for phase := range 4 {
		// First lose both bridges, then restore one. Finally the other
		// bridge comes back as its predecessor loses its cross-mesh link.
		for i := 1; i <= n; i++ {
			s := rooms[i]
			for _, p := range s.peers {
				p.Plan = links[i][p.slot]
				cross := (i <= n/2) != (p.slot <= n/2)
				if cross && (phase == 1 || phase == 2 && i != 1 && p.slot != 1 || phase == 3 && (i == 1 || p.slot == 1)) {
					p.Plan = route.Plan{}
				}
			}
		}
		// Quiet rounds cover the room diameter and one full refresh period.
		for step := range 24 + n + 36 {
			now = now.Add(interval)
			q.tick(&rooms, step, now)
		}
		for i := 1; i <= n; i++ {
			for _, p := range rooms[i].peers {
				cross := (i <= n/2) != (p.slot <= n/2)
				want := phase != 1 || !cross
				if got := p.Plan.Primary != "" || p.ViaID != ""; got != want {
					t.Fatalf("phase %d: reachability %d -> %d = %v", phase, i, p.slot, got)
				}
				rooms.verifyPath(t, byte(i), p.slot, p.selected)
				rooms.verifyPath(t, byte(i), p.slot, p.backup)
			}
		}
	}
	if q.changes == 0 || q.duplicates == 0 || q.lost == 0 {
		t.Fatal("workload missed impairments")
	}
	t.Logf("%d members, %d differential updates, %d drops, %d duplicates", n, q.changes, q.lost, q.duplicates)
}
