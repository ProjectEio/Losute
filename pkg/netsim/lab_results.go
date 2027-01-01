package netsim

import (
	"math"
	"slices"
	"time"
)

func (e *Edge) record(pt *Point, origin, at time.Time, recovered int) {
	delay := at.Sub(origin)
	if at.IsZero() || delay > 250*ms {
		return
	}
	pt.Received++
	e.Received++
	if delay <= TimelyDelay {
		pt.Timely++
		e.Timely++
	}
	millis := float64(delay) / 1e6
	e.latency[int(math.Ceil(millis))]++
	idx := origin.Unix() % 2
	e.delays[idx] = append(e.delays[idx], millis)
	pt.Recovered += recovered
	e.Recovered += recovered
}

func (e *Edge) summarize(second, ago int) {
	if second < 0 {
		return
	}
	pt := &e.History[len(e.History)-1-ago]
	delays := e.delays[second%2]
	if n := len(delays); n > 0 {
		slices.Sort(delays)
		pt.P95 = delays[(95*n-1)/100]
		pt.P99 = delays[(99*n-1)/100]
		pt.Goodput = float64(pt.Received*PayloadBytes*8) / 1000
	}
}

// Finish accounts for the remaining in-flight hops at the end of a trial.
func (l *Lab) Finish() {
	if len(l.forward) == 0 {
		return
	}
	l.drain(time.Unix(int64(l.Seconds+1), 0), l.Seconds-1)
	for _, e := range l.Edges {
		e.summarize(l.Seconds-1, 0)
	}
}

// Results pools delivery counts and full delay histograms across trials.
// Rank is computed after merging; averaging per-run percentiles is biased.
type Results struct {
	StressStats
	Sent, Received, Timely, Switches, Recovered, Relayed int
	WireBytes                                            int64
	hist                                                 [251]int
}

func (r *Results) Add(l *Lab) {
	r.SharedDrops += l.Stress.SharedDrops
	r.Stalls += l.Stress.Stalls
	r.GuardWindows += l.Stress.GuardWindows
	r.Rejected += l.Stress.Rejected
	r.Forwarded += l.Stress.Forwarded
	r.MissingReports += l.Stress.MissingReports
	for _, e := range l.Edges {
		r.Relayed += e.Relayed
		r.Sent += e.Sent
		r.Received += e.Received
		r.Timely += e.Timely
		r.Switches += e.Switches
		r.Recovered += e.Recovered
		r.WireBytes += e.WireBytes
		for i, n := range &e.latency {
			r.hist[i] += n
		}
	}
}
func (r *Results) Percentile(q float64) int {
	total := r.Received
	if total == 0 {
		return 0
	}
	rank := max(1, min(total, int(math.Ceil(q*float64(total)))))
	for i, n := range &r.hist {
		rank -= n
		if rank <= 0 {
			return i
		}
	}
	return 250
}
