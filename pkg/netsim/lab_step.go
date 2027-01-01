package netsim

import (
	"time"

	"losute/pkg/route"
)

func (l *Lab) Step() {
	if l.Paused {
		return
	}
	if l.dynamic != nil {
		l.dynamic.step(l)
	}
	now := time.Unix(int64(l.Seconds), 0)
	if l.previousRelayKbps != l.Config.RelayKbps {
		l.buckets = [4]route.RelayBudget{}
		l.previousRelayKbps = l.Config.RelayKbps
	}
	for i := range l.Nodes {
		l.Nodes[i] = NodeStats{UplinkKbps: l.uplinkLimit(i)}
	}
	for i, e := range l.Edges {
		for j, link := range e.paths {
			p := l.profile(i, j)
			p.Down = p.Down || !e.reachable[j]
			link.setProfile(p)
			// Each probe train starts a fresh queue and independent seed.
			// Reuse only the random source, never live link state.
			l.probeRNG.Seed(l.Config.Seed + int64(100000+l.Seconds*31+i*4+j))
			probeLink := linkState{profile: p, startTime: time.Unix(0, 0), rng: l.probeRNG}
			probe(&e.probes[j], &probeLink, now, j < 2)
		}
		e.History = append(e.History, Point{Sent: l.Config.Load})
		if len(e.History) > 60 {
			e.History = e.History[1:]
		}
		e.delays[l.Seconds%2] = e.delays[l.Seconds%2][:0]
		e.Sent += l.Config.Load
	}
	l.choose(now)
	next := now.Add(FeedbackInterval)
	advance := func(at time.Time) {
		for !next.After(at) {
			l.drain(next, l.Seconds)
			l.choose(next)
			next = next.Add(FeedbackInterval)
		}
		l.drain(at, l.Seconds)
	}
	for n := range l.Config.Load {
		t := now.Add(time.Duration(float64(time.Second) * float64(n) / float64(l.Config.Load)))
		advance(t)
		// Rotate simultaneous submissions on a shared uplink to avoid
		// giving the first pair permanent priority at every tick.
		for k := range l.Edges {
			if l.Config.UplinkKbps > 0 || l.Config.Scenario == "shared" || l.Config.Scenario == "chaos" {
				k = (k + n + l.Seconds) % len(l.Edges)
			}
			e := l.Edges[k]
			pt := &e.History[len(e.History)-1]
			if e.Via != "" {
				e.Relayed++
				e.relayHops += len(e.Via)
				l.send(forward{at: t, origin: t, flow: e, via: e.Via}, pt)
				continue
			}
			before := pt.WireBytes
			arrive, recovered := l.transmit(e, e.A, t, plain, pt, false)
			e.WireBytes += int64(pt.WireBytes - before)
			e.record(pt, t, arrive, recovered)
		}
	}
	// Feedback and relay arrivals continue after the final payload in a
	// second, even when a flow sends only one datagram per second.
	advance(now.Add(time.Second - time.Nanosecond))
	for _, e := range l.Edges {
		e.summarize(l.Seconds, 0)
		if l.Seconds > 0 {
			e.summarize(l.Seconds-1, 1)
		}
	}
	l.Seconds++
}
