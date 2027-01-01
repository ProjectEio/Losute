package netsim

import (
	"bytes"
	"slices"
	"time"

	"losute/pkg/route"
)

func (l *Lab) choose(at time.Time) {
	for _, e := range l.Edges {
		e.feedback(at, l.Config, &l.Stress)
	}
	l.observe(at)
	l.checkStalled(at)
	// Publish the forward-direction plan. Actual transmissions can come
	// from either endpoint when another member uses this pair as a hop.
	for _, e := range l.Edges {
		e.Plan = l.guards[e.A].Apply(at, e.rawPlan)
	}
	graph := l.topology(at)
	for _, e := range l.Edges {
		best := graph.selectRoute(e)
		if best.Via != e.Via {
			e.Switches++
		}
		e.Via = best.Via
	}
}

// transmit computes the earliest successful decode of one data group.
// The controller observes each frame only after its actual arrival time.
func (l *Lab) transmit(e *Edge, src int, at time.Time, data []byte, pt *Point, forwarding bool) (time.Time, int) {
	if e.Plan.Primary == "" {
		return time.Time{}, 0
	}
	e.linkSeq++
	pacer := e.pacer
	packets, err := pacer.ScheduleInto(&l.batch, l.guards[src].Apply(at, e.rawPlan), at, e.linkSeq, data, nil)
	if err != nil {
		e.pacer = pacer
		pt.Dropped++
		return time.Time{}, 0
	}
	node := &l.Nodes[src]
	if forwarding {
		if !l.buckets[src].Take(at, route.WireBytes(packets), l.Config.RelayKbps) {
			l.Stress.Rejected++
			pt.Dropped++
			return time.Time{}, 0
		}
		node.Forwarded++
		l.Stress.Forwarded++
	}
	e.pacer = pacer
	var local [18]delivery
	events := local[:0]
	for _, pkt := range packets {
		arrive, duplicateDelay := l.scheduleFrame(e, src, pt, pkt)
		if arrive.IsZero() {
			continue
		}
		ev := delivery{arrive, pkt.Frame}
		events = append(events, ev)
		if duplicateDelay > 0 {
			ev.at = arrive.Add(duplicateDelay)
			events = append(events, ev)
		}
	}
	slices.SortStableFunc(events, func(a, b delivery) int { return a.at.Compare(b.at) })
	for _, ev := range events {
		got, repaired := e.decoder.Push(ev.frame)
		if bytes.Equal(got, data) {
			return ev.at, repaired
		}
	}
	return time.Time{}, 0
}

// scheduleFrame accounts for shared uplink drops and per-path retransmission
// delays before queuing the feedback that the controller will observe.
func (l *Lab) scheduleFrame(e *Edge, src int, pt *Point, pkt route.Packet) (time.Time, time.Duration) {
	j := pathIdx(pkt.Path)
	link := e.paths[j]
	size := len(pkt.Frame) + route.Overhead
	pt.WireBytes += size
	e.tx[j]++
	e.lastSource[j] = src
	e.controls[j].Sent(pkt.At, len(pkt.Frame))
	node := &l.Nodes[src]
	node.WireBytes += size
	ready, ok := l.uplinks[src].admit(pkt.At, size, node.UplinkKbps)
	if !ok {
		node.SharedDrops++
		l.Stress.SharedDrops++
		return time.Time{}, 0
	}
	node.QueueMS = max(node.QueueMS, float64(ready.Sub(pkt.At))/float64(ms))
	out := link.evaluateAt(size, j < 2, ready)
	if j >= 2 && out.dropped {
		out = link.evaluateAt(size, false, ready.Add(100*ms))
		out.delay += 100 * ms
	}
	if out.dropped {
		return time.Time{}, 0
	}
	arrive := ready.Add(out.delay)
	if j >= 2 {
		if e.hol[j].After(arrive) {
			arrive = e.hol[j]
		}
		e.hol[j] = arrive
	}
	e.pending = append(e.pending, arrival{arrive, pkt.At, j, size, e.tx[j]})
	if out.duplicate {
		return arrive, out.dupExtraDelay
	}
	return arrive, 0
}
