package netsim

import (
	"slices"
	"time"
)

// Only timing and byte counts survive until feedback. Do not pin payloads
// in the receive queue after the decoder has consumed the group.
type arrival struct {
	at, tx     time.Time
	path, size int
	seq        uint64
}

type delivery struct {
	at    time.Time
	frame []byte
}

const FeedbackInterval = 167 * time.Millisecond

// Feedback is causal. Late frames stay in flight into the next receive window.
func (e *Edge) feedback(at time.Time, c Config, stats *StressStats) {
	slices.SortStableFunc(e.pending, func(a, b arrival) int { return a.at.Compare(b.at) })
	pending := e.pending[:0]
	for _, ev := range e.pending {
		if ev.at.After(at) {
			pending = append(pending, ev)
			continue
		}
		e.rx[ev.path].Observe(ev.seq, ev.tx.UnixMicro(), ev.size, ev.at)
	}
	clear(e.pending[len(pending):])
	e.pending = pending
	for j := range e.rx {
		report := e.rx[j].Snapshot(at)
		if reply := e.checkReply[j]; !reply.IsZero() && !reply.After(at) {
			e.controls[j].CheckPassed()
			e.checkReply[j] = time.Time{}
		}
		old := e.Samples[j]
		if e.probes[j].Up && suppressFeedback(at, c.Scenario, j) {
			stats.MissingReports++
			e.Samples[j] = e.controls[j].Tick(at, e.probes[j])
		} else {
			e.Samples[j] = e.controls[j].Feedback(at, e.probes[j], report, 0)
		}
		if !old.Stalled && e.Samples[j].Stalled {
			stats.Stalls++
		}
	}
	e.rawPlan = e.picker.Choose(e.Samples, c.Multi, c.FEC)
	if primary := e.rawPlan.Primary; primary != "" {
		if e.last != "" && e.last != primary {
			e.Switches++
		}
		e.last = primary
	}
}
