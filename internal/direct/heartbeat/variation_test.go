package heartbeat

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"losute/pkg/route"
)

// Deliver in simulated arrival order across an abrupt delay increase, a
// full outage and a return on a slower route. The clock never sleeps.
func TestChangingDelayAndOutage(t *testing.T) {
	const (
		shift      = 20
		disconnect = 70
		reconnect  = 95
		end        = 150
	)
	type response struct {
		id uint64
		at time.Time
	}
	var rejected, valid, offline, lost, reordered int
	for seed := range 50 {
		rng := rand.New(rand.NewPCG(uint64(seed), 919))
		start := time.Unix(100, 0)
		w := New(start, route.Sample{Up: true, RTT: 20, MinRTT: 20})
		var responses []response
		var highest uint64
		for i := range end {
			now := start.Add(time.Duration(i) * Interval)
			for len(responses) > 0 && !responses[0].at.After(now) {
				r := responses[0]
				responses = responses[1:]
				if !w.Pong(r.id, r.at) {
					rejected++
				}
				if r.id < highest {
					reordered++
				}
				highest = max(highest, r.id)
				valid++
			}
			id := w.Ping(now, false)
			if i >= disconnect && i < reconnect {
				if i == reconnect-1 && w.Sample.Up {
					t.Fatal("missed sustained outage")
				}
				continue
			}
			if (i >= shift+12 && i < disconnect || i >= reconnect+12) && !w.Sample.Up {
				offline++
			}
			delay := time.Duration(15+rng.IntN(10)) * time.Millisecond
			if i >= shift {
				if rng.IntN(10) == 0 {
					lost++
					continue
				}
				delay = time.Duration(510+rng.IntN(471)) * time.Millisecond
			}
			responses = append(responses, response{id, now.Add(delay)})
			slices.SortFunc(responses, func(a, b response) int { return a.at.Compare(b.at) })
		}
	}
	t.Logf("50 traces: %d replies, %d out of order, %d intermittent drops, %d rejected, %d offline ticks after settling", valid, reordered, lost, rejected, offline)
	if offline > 0 || rejected > 0 {
		t.Fatalf("valid replies lost after a delay change")
	}
}

func BenchmarkHeartbeatFeedback(b *testing.B) {
	for _, rtt := range []time.Duration{20 * time.Millisecond, 680 * time.Millisecond} {
		b.Run(rtt.String(), func(b *testing.B) {
			now := time.Unix(1, 0)
			w := New(now, route.Sample{Up: true, RTT: float64(rtt / time.Millisecond)})
			lag := uint64(rtt / Interval)
			b.ReportAllocs()
			for b.Loop() {
				seq := w.Ping(now, false)
				if seq > lag && !w.Pong(seq-lag, now.Add(rtt%Interval)) {
					b.Fatal("reply rejected")
				}
				now = now.Add(Interval)
			}
		})
	}
}
