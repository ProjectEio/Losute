package route

import (
	"bytes"
	"math"
	"math/rand/v2"
	"testing"
)

func chainTree() Tree {
	var tree Tree
	for i := 1; i < LastSlot; i++ {
		tree[i] = Branch{Parent: byte(i - 1), Leg: Leg{Cost: 11, RTT: 7}}
	}
	return tree
}

func knownSlot(slot byte) bool { return slot > 0 && slot <= LastSlot }

func TestFullRoomPathVector(t *testing.T) {
	tree := chainTree()
	b := tree.AppendTo(nil)
	var decoded Tree
	if len(b) != 1045 || !decoded.Decode(b) || decoded != tree {
		t.Fatal("full path vector round trip", len(b))
	}
	for i := 0; i < len(b); i++ {
		var short Tree
		if short.Decode(b[:i]) {
			t.Fatal("truncated table", i)
		}
	}
	last := 0
	decoded.Walk(254, 0, knownSlot, func(dst byte, v Vector) {
		last++
		if int(dst) != last || len(v.Hops) != last || v.Hops[0] != 254 || v.RTT != 7*float64(last) || v.Cost != float64(11*last+(last-1)*HopPenalty) {
			t.Fatal("path reconstruction", dst, v.Leg)
		}
	})
	if last != LastSlot-1 {
		t.Fatal("truncated long route", last)
	}
	decoded.Walk(254, 126, knownSlot, func(dst byte, v Vector) {
		if dst >= 126 {
			t.Fatal("reflected route contained receiver")
		}
	})
	var empty Tree
	if !decoded.Decode(empty.AppendTo(nil)) || empty != decoded {
		t.Fatal("withdrawals left stale rows")
	}
}

func TestLoopAndUnknownPrefix(t *testing.T) {
	tree := chainTree()
	tree[1].Parent = 5
	tree[10].Parent = 0
	tree[20].Parent = 0
	tree[26].Parent = 230
	tree[231].Parent = 0
	var count int
	tree.Walk(254, 244, func(slot byte) bool { return slot != 15 }, func(dst byte, v Vector) {
		if dst >= 10 && dst < 15 || dst >= 20 && dst < 26 || dst >= 231 && dst < 244 {
			count++
			return
		}
		t.Fatalf("invalid route %d %v", dst, []byte(v.Hops))
	})
	if count != 24 {
		t.Fatalf("independent subtrees not retained %d", count)
	}
	for _, index := range []int{1, 1 + 31, 33} {
		b := tree.AppendTo(nil)
		b[index] = 255
		var bad Tree
		if bad.Decode(b) {
			t.Fatal("invalid slot accepted")
		}
	}
}

// Compare the paths learned exclusively from neighbor advertisements with
// graph reachability. Partitions must drain even if old paths point around
// a ring. During convergence no node may be present twice in a path.
func TestVectorConvergence(t *testing.T) {
	rng := rand.New(rand.NewPCG(11, 23))
	const n = 17
	type graph [n + 1][n + 1]Leg
	for trial := range 40 {
		var g graph
		var nodes [n + 1]Tree
		for a := 1; a <= n; a++ {
			for b := a + 1; b <= n; b++ {
				if b != a+1 && rng.IntN(8) != 0 {
					continue
				}
				g[a][b], g[b][a] = Leg{10, 6}, Leg{10, 6}
				if trial%2 != 0 {
					g[a][b].Cost = float64(1 + rng.IntN(780))
					g[b][a].Cost = float64(1 + rng.IntN(780))
				}
			}
		}
		for phase := range 3 {
			if phase == 1 {
				for a := 1; a <= n/2; a++ {
					for b := n/2 + 1; b <= n; b++ {
						g[a][b], g[b][a] = Leg{}, Leg{}
					}
				}
			}
			if phase == 2 {
				g[1][n], g[n][1] = Leg{70, 35}, Leg{120, 55}
			}
			for round := 0; round <= n; round++ {
				var next [n + 1]Tree
				for i := 1; i <= n; i++ {
					var out Export
					for j := 1; j <= n; j++ {
						if g[i][j].Cost == 0 {
							continue
						}
						out.Direct(byte(j), g[i][j], "udp4")
						out.Source(byte(j), &nodes[j])
						nodes[j].Walk(byte(j), byte(i), knownSlot, func(slot byte, v Vector) {
							if bytes.IndexByte([]byte(v.Hops), byte(i)) >= 0 {
								t.Fatal("self in learned route")
							}
							out.Learn(slot, v, g[i][j].Through(v.Leg))
						})
					}
					next[i] = *out.Finish()
				}
				if next == nodes {
					break
				}
				nodes = next
			}
			// Independent all-pairs minimum costs, including the cost of
			// forwarding at intermediate nodes. Exercise asymmetric links.
			var want [n + 1][n + 1]float64
			const penalty = HopPenalty + transitMargin
			for a := 1; a <= n; a++ {
				for b := 1; b <= n; b++ {
					if a == b {
						continue
					}
					want[a][b] = math.Inf(1)
					if g[a][b].Cost != 0 {
						want[a][b] = g[a][b].Cost + penalty
					}
				}
			}
			for k := 1; k <= n; k++ {
				for a := 1; a <= n; a++ {
					for b := 1; b <= n; b++ {
						want[a][b] = min(want[a][b], want[a][k]+want[k][b])
					}
				}
			}
			for a := 1; a <= n; a++ {
				var got [n + 1]float64
				nodes[a].Walk(byte(a), 0, knownSlot, func(dst byte, v Vector) {
					got[dst] = v.exportCost(len(v.Hops)) + penalty
					for i := 0; i < len(v.Hops); i++ {
						to := dst
						if i+1 < len(v.Hops) {
							to = v.Hops[i+1]
						}
						if g[v.Hops[i]][to].Cost == 0 {
							t.Fatal("phantom edge", v.Hops[i], to)
						}
					}
				})
				for b := 1; b <= n; b++ {
					if math.IsInf(want[a][b], 1) {
						want[a][b] = 0
					}
					if got[b] != want[a][b] {
						t.Fatalf("trial %d phase %d %d->%d, cost %v want %v", trial, phase, a, b, got[b], want[a][b])
					}
				}
			}
		}
	}
}

func FuzzRouteTree(f *testing.F) {
	t := chainTree()
	f.Add(t.AppendTo(nil))
	f.Add([]byte{0})
	f.Fuzz(func(t *testing.T, b []byte) {
		var tree Tree
		if !tree.Decode(b) {
			return
		}
		if !bytes.Equal(tree.AppendTo(nil), b) {
			t.Fatal("noncanonical tree")
		}
		tree.Walk(1, 2, knownSlot, func(dst byte, v Vector) {
			var seen [256]bool
			seen[dst], seen[2] = true, true
			for i := 0; i < len(v.Hops); i++ {
				if slot := v.Hops[i]; !knownSlot(slot) || seen[slot] {
					t.Fatal("invalid route")
				} else {
					seen[slot] = true
				}
			}
		})
	})
}

func BenchmarkTable254(b *testing.B) {
	var t Tree
	for i := 1; i < LastSlot; i++ {
		t[i].Leg = Leg{13, 10}
	}
	raw := t.AppendTo(nil)
	b.ReportAllocs()
	for b.Loop() {
		var table Tree
		table.Decode(raw)
		table.Walk(254, 253, knownSlot, func(byte, Vector) {})
	}
}

func TestRouteMetricPrecision(t *testing.T) {
	for code := range uint32(1024) {
		ms := decodeRTT(code)
		if encodeRTT(ms) != code || code != 0 && ms <= decodeRTT(code-1) {
			t.Fatalf("code %d round trip %v", code, ms)
		}
	}
	if encodeRTT(1e6) != 1023 || decodeRTT(encodeRTT(.1)) == 0 {
		t.Fatal("RTT clipped")
	}
	var out Export
	for i, name := range names {
		out.Direct(byte(i+1), Leg{3, .25}, name)
	}
	var tree Tree
	if !tree.Decode(out.Finish().AppendTo(nil)) {
		t.Fatal("decoding")
	}
	for i, name := range names {
		if edge := tree[i+1]; edge.Network.String() != name || edge.RTT != .25 || edge.Cost != 3 {
			t.Fatal("incorrect link", edge)
		}
	}
}

func TestDeltaAtomicAndCanonical(t *testing.T) {
	base := chainTree()
	next := base
	next[3] = Branch{}
	next[4].Parent = 0
	next[121].Network = 3
	next[121].RTT = .25
	next[250].Cost = 4095
	patch := next.AppendDelta(nil, &base)
	if len(patch) != DeltaSize(4) {
		t.Fatal(len(patch))
	}
	for i := 0; i < len(patch); i++ {
		trial := base
		if trial.ApplyDelta(patch[:i]) || trial != base {
			t.Fatal("truncated delta accepted", i)
		}
	}
	for _, bad := range []byte{0, 3, 4, 255} {
		invalid := bytes.Clone(patch)
		invalid[11] = bad
		trial := base
		if trial.ApplyDelta(invalid) || trial != base {
			t.Fatal("partial commit", bad)
		}
	}
	if !base.ApplyDelta(patch) || base != next {
		t.Fatal("round trip")
	}
}

func FuzzRouteDelta(f *testing.F) {
	base := chainTree()
	next := base
	next[19] = Branch{}
	next[20].Parent = 0
	f.Add(next.AppendDelta(nil, &base))
	f.Add([]byte{1, 1, 0, 0, 0, 0})
	f.Add([]byte{1, 254, 0, 0, 16, 1})
	f.Fuzz(func(t *testing.T, b []byte) {
		got := base
		if !got.ApplyDelta(b) {
			if got != base {
				t.Fatal("partial update")
			}
			return
		}
		var round Tree
		if !round.Decode(got.AppendTo(nil)) || round != got {
			t.Fatal("invalid updated tree")
		}
	})
}

func TestResolvePrefixFromSameNeighbor(t *testing.T) {
	// A and B report C -> D -> E with different costs. The winning
	// path to C goes through A and the cheapest D vector through B.
	const a, b, c, d, e = 1, 2, 3, 4, 5
	var left, right Tree
	left[c] = Branch{Leg: Leg{1, 1}}
	left[d] = Branch{Parent: c, Network: 2, Leg: Leg{21, 7}}
	left[e] = Branch{Parent: d, Leg: Leg{5, 1}}
	right[c] = Branch{Leg: Leg{5, 3}}
	right[d] = Branch{Parent: c, Leg: Leg{1, 1}}
	right[e] = Branch{Parent: d, Leg: Leg{3, 1}}
	build := func() Tree {
		var out Export
		for from, t := range map[byte]*Tree{a: &left, b: &right} {
			leg := Leg{2, 2}
			out.Direct(from, leg, "udp4")
			out.Source(from, t)
			t.Walk(from, 6, knownSlot, func(slot byte, v Vector) { out.Learn(slot, v, leg.Through(v.Leg)) })
		}
		return *out.Finish()
	}
	got := build()
	if got[c].Parent != a || got[d] != left[d] || got[e] != left[e] {
		t.Fatal("missing or mixed branch", got[c], got[d], got[e])
	}
	left[d] = Branch{}
	got = build()
	if got[d].Cost != 0 || got[e].Cost != 0 {
		t.Fatal("withdrawn prefix resurrected")
	}
	left[d] = Branch{Parent: e, Leg: Leg{3, 1}}
	got = build()
	if got[d].Cost != 0 || got[e].Cost != 0 {
		t.Fatal("unrelated edge accepted")
	}
}

func TestExportRejectsCyclesDuringAlignment(t *testing.T) {
	// Even a malformed alternative must not turn a checking ancestor
	// into an already validated prefix.
	var source Tree
	source[4] = Branch{Parent: 3, Leg: Leg{1, 1}}
	source[3] = Branch{Parent: 4, Leg: Leg{1, 1}}
	var e Export
	e.Source(1, &source)
	e.Source(2, &source)
	e.consider(3, 1, 3, 5, source[3])
	e.consider(4, 2, 3, 5, source[4])
	got := e.Finish()
	if got[3].Cost != 0 || got[4].Cost != 0 {
		t.Fatal("cyclic prefix exported")
	}
}

func TestExportReselectsWholeBranch(t *testing.T) {
	// The cheapest path to D comes from B via C, but C is reached via A,
	// which has already withdrawn D. X has an intact independent route.
	const a, b, c, d, x = 1, 2, 3, 4, 5
	var left, right, spare Tree
	left[c] = Branch{Leg: Leg{2, 2}}
	right[c] = Branch{Leg: Leg{4, 4}}
	right[d] = Branch{Parent: c, Leg: Leg{2, 2}}
	spare[d] = Branch{Network: 3, Leg: Leg{125, 93}}
	build := func() Tree {
		var routes Export
		routes.Direct(d, Leg{260, 245}, "tcp4")
		for id, tree := range map[byte]*Tree{a: &left, b: &right, x: &spare} {
			leg := Leg{5, 5}
			routes.Direct(id, leg, "udp4")
			routes.Source(id, tree)
			tree.Walk(id, 6, knownSlot, func(slot byte, v Vector) {
				routes.Learn(slot, v, leg.Through(v.Leg))
			})
		}
		return *routes.Finish()
	}
	got := build()
	if got[c].Parent != a || got[d].Parent != x || got[d].Network != 3 || got[d].RTT != 93 {
		t.Fatal("intact alternative hidden", got[c], got[d])
	}
	spare[d] = Branch{}
	got = build()
	if got[d].Parent != 0 || got[d].Network != 2 || got[d].RTT != 245 {
		t.Fatal("direct alternative dropped", got[d])
	}
}
