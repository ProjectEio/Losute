package route

import "time"

// Keep the table out of the draft copied for each reservation. Only an
// accepted datagram commits a binding. Two ways share each hash bucket.
type binding struct {
	id                      uint32
	path                    string
	last, spill, trialUntil time.Time
	challenger              string
	challenged, timely      time.Time
}

type flowlet struct {
	binding
	wait                       time.Duration
	offered, burstUntil, since time.Time
}

const flowBuckets = 256

type flowTable [flowBuckets][2]flowlet

func (t *flowTable) slot(id uint32) *flowlet {
	bucket := &t[id%uint32(len(t))]
	oldest := &bucket[0]
	for i := range bucket {
		if bucket[i].id == id {
			return &bucket[i]
		}
		if bucket[i].last.Before(oldest.last) {
			oldest = &bucket[i]
		}
	}
	return oldest
}

// Preserve the application's observed cadence for frame bursts. A quiet
// interval may fund one batch, never a permanent extension of the queue.
// Returns the effective admission window and whether this datagram qualifies
// for the FQ-CoDel sparse interactive (mice/VoIP) fast lane.
func (s *Pacer) flowWindow(p *Plan, now time.Time, size int, capacity float64, window time.Duration) (time.Duration, bool) {
	gap := MaxQueue
	pending := false
	if p.Flow != 0 && s.flows != nil {
		f := s.flows.slot(p.Flow)
		if f.id == p.Flow {
			// Refused offers still belong to the application clock. Congested
			// writers must not create a fictitious idle period and earn credit.
			gap = now.Sub(f.offered)
			pending = now.Sub(f.last) < f.wait
			f.offered = now
			credit := f.burstUntil.Sub(now)
			if gap > window {
				f.burstUntil = now.Add(min(MaxQueue, gap))
			}
			if !p.draining {
				window = max(window, credit)
			}
		}
	}
	// FQ-CoDel sparse interactive fast-lane predicate: small packets
	// (<=320B wire, covering game input, VoIP, DNS, pure ACKs) arriving at a
	// sparse cadence (>=4ms gap, <=250pps) while competing with larger bulk
	// traffic (mean > 1.5*size) get dedicated headroom & front-of-pacer priority.
	mean := s.mean
	if mean == 0 && s.packets > 0 {
		mean = float64(s.bytes) / float64(s.packets)
	}
	mice := !pending && size <= 320 && mean > float64(size)*1.5 && gap >= 4*time.Millisecond
	if mice {
		return MaxQueue, true
	}
	if p.Flow == 0 || s.flows == nil || gap < window || p.draining || window == MaxQueue {
		return window, false
	}
	if float64(size) < s.mean {
		// Budget for one typical packet and a maximum-size packet
		// straddling the boundary. The writer still charges every byte.
		quantum := time.Duration((s.mean + float64(FrameOverhead+MaxPayload)) / capacity * float64(time.Second))
		return min(MaxQueue, window+quantum), false
	}
	return window, false
}

func (p *Plan) affinityWindow() time.Duration {
	return affinityWindow(p.Paths)
}

func affinityWindow(paths []Sample) time.Duration {
	low, high := paths[0].RTT, paths[0].RTT
	for i := range paths {
		v := &paths[i]
		low = min(low, v.RTT)
		high = max(high, v.RTT+2*v.Jitter)
	}
	// After a full local queue and the propagation skew have elapsed,
	// the previous packet no longer constrains this path decision.
	return MaxQueue + time.Duration((high-low)*float64(time.Millisecond)/2)
}

func (v Sample) available() bool {
	return v.Up && !v.Late && !v.Stalled && !v.tailDrop && v.Queue < queueBudgetMS
}

// The transit queue includes changes in propagation delay. Positive
// delivery allows a bound stream to compare RTT with an idle alternative.
// New flows still respect the queue budget.
func (v Sample) delivering() bool {
	return v.Up && !v.Stalled && !v.tailDrop && !v.unconfirmed && !v.Late && v.Delivery > 0
}

func (s *Pacer) remember(p *Plan, now time.Time, path string) *flowlet {
	if s.flows == nil {
		s.flows = new(flowTable)
	}
	f := s.flows.slot(p.Flow)
	if f.id != p.Flow {
		*f = flowlet{binding: binding{id: p.Flow, path: path, last: now}, offered: now, since: now}
		if !p.stream {
			return f
		}
	}
	if p.stream {
		if path != f.path || now.Sub(f.last) >= PathIdle {
			f.binding = binding{id: p.Flow, path: path}
		}
		if p.Paths[0].delivering() {
			f.timely = now
		}
		f.last = now
		return f
	}
	// A single spill starts a measurement interval. Only a subsequent
	// assignment after that interval can move the binding.
	lifetime := p.affinityWindow()
	if now.Sub(f.last) >= lifetime {
		f.since = now
	}
	if !p.bound(f, now, lifetime) {
		f.binding = binding{id: p.Flow, path: path, last: now}
		return f
	}
	f.last = now
	if f.path != path && f.spill.IsZero() {
		f.spill = now
	}
	return f
}

// Reconsider an active binding only after the writer has actually
// overflowed and enough time has elapsed to observe its response.
func (p *Plan) bound(f *flowlet, now time.Time, lifetime time.Duration) bool {
	if now.Sub(f.last) >= lifetime {
		return false
	}
	for i := range p.Paths {
		v := &p.Paths[i]
		if v.Name == f.path {
			return v.available() && (f.spill.IsZero() || now.Before(f.trialUntil) || now.Sub(f.spill) < v.ResponseBudget())
		}
	}
	return false
}

// StreamPlan keeps a TCP connection on one writer. Reordering a window
// across independent paths triggers fast retransmit in the inner TCP stack.
// Assign different connections independently, and reselect a failed writer.
func (s *Pacer) StreamPlan(p Plan, now time.Time) Plan {
	if len(p.Paths) == 0 || p.Flow == 0 {
		return p
	}
	p.stream = true
	p.Paths = s.streamWriter(&p, now)
	p.late = nil
	p.Primary, p.Secondary = p.Paths[0].Name, ""
	p.pacing = parallelBudget{}
	p.SharedGroup = [maxPaths]uint8{}
	p.dropRedundancy()
	return p
}

func (s *Pacer) streamWriter(p *Plan, now time.Time) []Sample {
	primary := p.Paths[:1:1]
	if s.flows == nil {
		return primary
	}
	f := s.flows.slot(p.Flow)
	if f.id == p.Flow && now.Sub(f.last) < PathIdle {
		for i, v := range p.Paths {
			if v.Name == f.path && (v.available() || v.delivering() || f.awaitingReport(v, now)) {
				if f.switchStream(v, p.Paths[0], now) {
					return primary
				}
				return p.Paths[i : i+1 : i+1]
			}
		}
		// Late paths are excluded from new assignments by the selector.
		for i, v := range p.late {
			if v.Name == f.path && f.awaitingReport(v, now) {
				return p.late[i : i+1 : i+1]
			}
		}
	}
	if len(p.Paths) == 1 {
		return primary
	}
	// A retired connection must not steer its successor to an idle
	// TCP carrier after a full feedback horizon has elapsed.
	name := s.assignFlow(p, now, min(PathIdle, ReportInterval+p.Paths[0].ResponseBudget()))
	for i, v := range p.Paths {
		if v.Name == name {
			return p.Paths[i : i+1 : i+1]
		}
	}
	return primary
}

// Empty delivery reports and late probes can describe the same delayed
// flight. Both consume a single horizon after the last positive sample.
// A stalled or withdrawn path never receives this grace period.
func (f *binding) awaitingReport(v Sample, now time.Time) bool {
	return v.Up && !v.Stalled && !f.timely.IsZero() && now.Sub(f.timely) < min(ReportInterval, v.ResponseBudget())
}

// Changing writers reorders the inner TCP window. Confirm a material gain
// over two reports and one response before moving a working UDP stream.
// A blocked TCP carrier can escape head-of-line blocking immediately.
func (f *binding) switchStream(old, best Sample, now time.Time) bool {
	if old.Name == best.Name || !best.available() || !old.needsHandoff(best) {
		f.challenger = ""
		return false
	}
	if isTCP(old.Name) && !isTCP(best.Name) && best.ResponseBudget() < old.ResponseBudget() {
		return true
	}
	// Transit inflation includes propagation. An idle sibling has no
	// queue samples, so compare the measured round trips on both paths.
	faster := best.RTT+best.Jitter < old.RTT-old.Jitter
	if best.Delivery > 0 {
		faster = faster || best.Queue+best.Jitter < old.Queue-old.Jitter
	}
	cleaner := old.lossy() && best.Loss < old.Loss && best.Burst <= old.Burst && best.ResponseBudget() <= old.ResponseBudget()+MaxQueue
	if !faster && !cleaner {
		f.challenger = ""
		return false
	}
	if f.challenger != best.Name || now.Before(f.challenged) {
		f.challenger, f.challenged = best.Name, now
	}
	return now.Sub(f.challenged) >= confirmationTime(old, best)
}

func (s *Pacer) stickyPath(p *Plan, now time.Time) string {
	return s.stickyPathFor(p, now, false)
}

func (s *Pacer) stickyPathFor(p *Plan, now time.Time, mice bool) string {
	if p.Flow == 0 || len(p.Paths) < 2 {
		return ""
	}
	if mice {
		// Sparse interactive flows (game/VoIP) prefer the lowest-latency
		// eligible UDP path rather than load-balancing onto high-RTT secondaries.
		best := ""
		bestScore := 1e18
		for _, v := range p.Paths {
			if isTCP(v.Name) || !v.available() {
				continue
			}
			score := v.RTT + 2*v.Jitter + v.Queue
			if score < bestScore {
				bestScore, best = score, v.Name
			}
		}
		if best != "" {
			return best
		}
	}
	lifetime := p.affinityWindow()
	if s.flows != nil {
		f := s.flows.slot(p.Flow)
		if f.id == p.Flow && p.bound(f, now, lifetime) {
			return f.path
		}
	}
	if s.flows == nil {
		return ""
	}
	return s.assignFlow(p, now, lifetime)
}

// Assign whole flows to writers. Equal-rate sockets get equal shares,
// including TCP-only pairs. Penalize time lost to path skew over one
// feedback horizon. Established flows do not migrate on a rate update.
func (s *Pacer) assignFlow(p *Plan, now time.Time, lifetime time.Duration) string {
	var active [maxPaths]int
	for i := range s.flows {
		for j := range s.flows[i] {
			f := &s.flows[i][j]
			if f.id == 0 || f.id == p.Flow || now.Sub(f.last) >= lifetime {
				continue
			}
			for k := range p.Paths {
				if p.Paths[k].Name == f.path {
					active[k]++
					break
				}
			}
		}
	}
	best := ""
	var share float64
	primary := p.Paths[0]
	if p.stream && active[0] == 0 && primary.available() {
		return primary.Name
	}
	for i, v := range p.Paths {
		if !v.available() {
			continue
		}
		rate := v.rate()
		// An unused socket starts with a conservative pacing rate. Give
		// it a share of new flows so it can measure its actual delivery.
		if active[i] == 0 && v.Delivery == 0 && !p.SameBottleneck(0, i) {
			rate = max(rate, primary.rate()/float64(max(active[0], 1)))
		}
		// Compare service over one report and its return trip. Only the
		// extra response time of the alternate reduces its share.
		horizon := ReportInterval + primary.ResponseBudget()
		skew := max(0, v.ResponseBudget()-primary.ResponseBudget())
		projected := rate * (1 - v.Loss) / float64(active[i]+1)
		projected *= float64(horizon) / float64(horizon+skew)
		if projected > share {
			share, best = projected, v.Name
		}
	}
	return best
}
