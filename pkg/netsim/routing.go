package netsim

import (
	"bytes"
	"slices"
	"sort"
	"time"

	"losute/pkg/route"
)

// One virtual tick contains all four direct routing tables. The lab models
// the converged choices and the actual forwarding delay separately. Live
// advertisement timing is exercised by the ICE integration tests.
type topology struct {
	legs  [4][4]route.Leg
	offer [4]bool
}

func (l *Lab) topology(at time.Time) topology {
	var t topology
	if !l.Config.Relay {
		return t
	}
	for i, enabled := range l.Config.Helpers {
		t.offer[i] = enabled && !l.buckets[i].Blocked(at)
	}
	for _, e := range l.Edges {
		leg := e.pacer.RelayLeg(e.Plan, at)
		t.legs[e.A][e.B], t.legs[e.B][e.A] = leg, leg
	}
	return t
}

const names = "ABCD"

var paths = func() [4][4]string {
	var result [4][4]string
	for i := range result {
		for j := range result[i] {
			result[i][j] = string([]byte{names[i], names[j]})
		}
	}
	return result
}()

func (t *topology) selectRoute(e *Edge) route.Hop {
	var best route.Hop
	for i, offer := range t.offer {
		first := t.legs[e.A][i]
		if !offer || i == e.B || first.Cost == 0 {
			continue
		}
		last := t.legs[i][e.B]
		// The other volunteer can also improve a reachable but slow leg.
		j := 6 - e.A - e.B - i
		if t.offer[j] {
			tail := t.legs[i][j].Through(t.legs[j][e.B])
			if tail.ExportThrough(last) {
				best = best.Connect(paths[i][j], first, tail, e.Via)
				continue
			}
		}
		best = best.Connect(names[i:i+1], first, last, e.Via)
	}
	return best.Prefer(e.Plan.Leg(), e.Via)
}

// Each hop must first finish decoding. In-flight datagrams retain their
// original source route even if a new route wins before the next hop.
type forward struct {
	at, origin       time.Time
	flow             *Edge
	via              string
	index, recovered int
}

var plain = bytes.Repeat([]byte{1}, PayloadBytes)
var wrapped = [3][]byte{nil, bytes.Repeat([]byte{2}, PayloadBytes+route.RelayOverhead), bytes.Repeat([]byte{2}, PayloadBytes+route.RelayOverhead+1)}

func (l *Lab) send(ev forward, pt *Point) {
	e := ev.flow
	src, dst := e.A, e.B
	if ev.index > 0 {
		src = int(ev.via[ev.index-1] - 'A')
		if !l.Config.Helpers[src] || !l.Config.Relay {
			pt.Dropped++
			return
		}
	}
	if ev.index < len(ev.via) {
		dst = int(ev.via[ev.index] - 'A')
	}
	before := pt.WireBytes
	arrive, recovered := l.transmit(l.pairs[src][dst], src, ev.at, wrapped[len(ev.via)], pt, ev.index > 0)
	e.WireBytes += int64(pt.WireBytes - before)
	if arrive.IsZero() || arrive.Sub(ev.origin) > 250*ms {
		return
	}
	ev.recovered += recovered
	if ev.index == len(ev.via) {
		e.record(pt, ev.origin, arrive, ev.recovered)
		return
	}
	ev.index++
	ev.at = arrive
	i := sort.Search(len(l.forward), func(i int) bool { return l.forward[i].at.After(arrive) })
	l.forward = slices.Insert(l.forward, i, ev)
}

// Keep the previous window editable when an intermediate hop crosses it.
func (l *Lab) drain(until time.Time, second int) {
	head := 0
	for head < len(l.forward) && !l.forward[head].at.After(until) {
		ev := l.forward[head]
		l.forward[head] = forward{}
		head++
		e := ev.flow
		pt := &e.History[len(e.History)-1-(second-int(ev.origin.Unix()))]
		l.send(ev, pt)
	}
	if head == 0 {
		return
	}
	n := copy(l.forward, l.forward[head:])
	clear(l.forward[n:])
	l.forward = l.forward[:n]
}
