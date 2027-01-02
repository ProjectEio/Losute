package route

import (
	"math"
	"slices"
)

// A room has one /24. Slots 0 and 255 never identify members. The root
// is implicit. A zero parent denotes a direct edge to that root.
const LastSlot = 254

type Branch struct {
	Parent  byte
	Network Transport
	Leg
}

// Tree is a prefix-compressed path vector. Nodes sharing a prefix also
// share that prefix's wire cost. Leg holds only the last edge's metrics.
type Tree [LastSlot + 1]Branch

// Vector describes one route learned from a neighbor. Hops contains raw
// slot bytes starting with that neighbor and excluding the destination.
type Vector struct {
	Hops string
	Leg
	Edge Branch
}

// A route to a downstream member can be much faster through another
// volunteer even while the direct ICE link still works. Price every
// additional hop, then prefer fewer hops and the lowest first slot on a
// tie. Additive costs give all destinations behind a branch the same
// best prefix. Rank the quantized weights that neighbors actually see.
const transitMargin = 24

func (l Leg) exportCost(hops int) float64 {
	return math.Round(l.Cost) + float64(hops-1)*transitMargin
}

// ExportThrough is the two-leg case used by the four-member simulator.
func (l Leg) ExportThrough(direct Leg) bool {
	return l.Cost > 0 && (direct.Cost == 0 || l.exportCost(2) < direct.exportCost(1))
}

type Export struct {
	tree, direct Tree
	checked      [LastSlot + 1]byte
	sources      [LastSlot + 1]*Tree
	first        [LastSlot + 1]byte
	depth        [LastSlot + 1]byte
	cost         [LastSlot + 1]float64
}

// Source records the current, validated tree of an eligible volunteer.
// Its edges can resolve a prefix conflict while several views converge.
func (e *Export) Source(slot byte, advertised *Tree) {
	e.sources[slot] = advertised
}

func (e *Export) Direct(dst byte, leg Leg, network string) {
	idx := slices.Index(names[:], NetworkOf(network))
	if idx < 0 {
		return
	}
	e.direct[dst] = Branch{Leg: leg, Network: Transport(idx)}
	e.consider(dst, dst, 1, leg.exportCost(1), e.direct[dst])
}

// Learn considers a route validated by Tree.Walk.
func (e *Export) Learn(dst byte, v Vector, leg Leg) {
	// Every learned path pays at least one whole transit margin on
	// top of its rounded cost. Skip routes that lose even before that.
	if cost := e.cost[dst]; cost > 0 && cost <= leg.Cost {
		return
	}
	edge := v.Edge
	edge.Parent = v.Hops[len(v.Hops)-1]
	depth := len(v.Hops) + 1
	e.consider(dst, v.Hops[0], byte(depth), leg.exportCost(depth), edge)
}

func (e *Export) consider(dst, first, depth byte, cost float64, edge Branch) {
	old := e.cost[dst]
	if old != 0 {
		if cost > old || cost == old && depth > e.depth[dst] {
			return
		}
		if cost == old && depth == e.depth[dst] && first >= e.first[dst] {
			return
		}
	}
	e.tree[dst] = edge
	e.first[dst], e.depth[dst], e.cost[dst] = first, depth, cost
}

// A cheaper prefix can arrive before the downstream metrics agree.
// In that case use the cheapest complete path still represented by a
// single current neighbor. Never graft a withdrawn tail onto a new prefix.
func (e *Export) reselect(slot byte) {
	e.tree[slot], e.cost[slot] = Branch{}, 0
	if direct := e.direct[slot]; direct.Cost > 0 {
		e.consider(slot, slot, 1, direct.exportCost(1), direct)
	}
	for id, source := range &e.sources {
		if source == nil || source[slot].Cost == 0 || id == int(slot) {
			continue
		}
		edge, via := source[slot], byte(id)
		if edge.Parent == 0 {
			edge.Parent = via
		}
		parent := edge.Parent
		if !e.validate(parent) || e.first[parent] != via {
			continue
		}
		cost := e.cost[parent] + HopPenalty + transitMargin + math.Round(edge.Cost)
		e.consider(slot, via, e.depth[parent]+1, cost, edge)
	}
}

func (e *Export) validate(slot byte) bool {
	const (
		visiting = 1
		valid    = 2
	)
	if state := e.checked[slot]; state != 0 {
		return state == valid
	}
	parent := e.tree[slot].Parent
	if parent == 0 {
		return e.tree[slot].Cost > 0
	}
	e.checked[slot] = visiting
	if !e.validate(parent) || e.first[slot] != e.first[parent] || e.depth[slot] != e.depth[parent]+1 {
		e.reselect(slot)
	}
	if e.tree[slot].Cost == 0 {
		return false
	}
	e.checked[slot] = valid
	return true
}

func (e *Export) Finish() *Tree {
	for i := 1; i <= LastSlot; i++ {
		if e.depth[i] > 1 {
			e.validate(byte(i))
		}
	}
	return &e.tree
}

func (t *Tree) SameTopology(other *Tree) bool {
	for i := range t {
		a, b := &t[i], &other[i]
		if a.Parent != b.Parent || a.Network != b.Network || (a.Cost > 0) != (b.Cost > 0) {
			return false
		}
	}
	return true
}

func (t *Tree) MetricsChanged(other *Tree) bool {
	for i := range t {
		a, b := &t[i], &other[i]
		if (a.RTT == 0 && b.RTT > 0) || math.Abs(a.Cost-b.Cost) > max(8, a.Cost*.15) || math.Abs(a.RTT-b.RTT) > max(4, a.RTT*.15) {
			return true
		}
	}
	return false
}

// Walk expands each shared prefix once. An advertisement containing us,
// an absent slot, a dangling parent or a cycle cannot install that branch
// or its descendants. Other independent branches remain usable.
func (t *Tree) Walk(root, self byte, known func(byte) bool, visit func(byte, Vector)) {
	first := string([]byte{root})
	// A table containing only direct links needs no recursion, cycle
	// tracking or per-slot prefix storage. Keep that work off its stack.
	for i := 1; i <= LastSlot; i++ {
		if t[i].Parent != 0 {
			t.walkBranches(root, self, first, known, visit)
			return
		}
	}
	for i := 1; i <= LastSlot; i++ {
		slot := byte(i)
		if t[i].Cost > 0 && slot != root && slot != self && known(slot) {
			visit(slot, Vector{Hops: first, Leg: t[i].Leg, Edge: t[i]})
		}
	}
}

func (t *Tree) walkBranches(root, self byte, first string, known func(byte) bool, visit func(byte, Vector)) {
	type prefix struct {
		seen  bool
		next  string
		value Vector
	}
	var state [LastSlot + 1]prefix
	var expand func(byte) bool
	expand = func(slot byte) bool {
		if slot == self || slot == root {
			return false
		}
		p := &state[slot]
		if p.seen {
			return p.value.Hops != ""
		}
		p.seen = true
		edge := t[slot]
		if edge.Cost == 0 || !known(slot) {
			return false
		}
		v := Vector{Hops: first, Leg: edge.Leg, Edge: edge}
		if prev := edge.Parent; prev != 0 {
			if !expand(prev) {
				return false
			}
			a := &state[prev]
			if a.next == "" {
				a.next = a.value.Hops + string([]byte{prev})
			}
			v.Hops = a.next
			v.Cost += a.value.Cost + HopPenalty
			v.RTT += a.value.RTT
		}
		p.value = v
		visit(slot, v)
		return true
	}
	for i := 1; i <= LastSlot; i++ {
		if t[i].Cost > 0 {
			expand(byte(i))
		}
	}
}
