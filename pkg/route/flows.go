package route

import "time"

// Keep the table out of the draft copied for each reservation. Only an
// accepted datagram commits a binding. Two ways share each hash bucket.
type binding struct {
	id          uint32
	path        string
	last, spill time.Time
}

type flowlet struct {
	binding
	offered, burstUntil time.Time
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
func (s *Pacer) flowWindow(p *Plan, now time.Time, size int, capacity float64, window time.Duration) time.Duration {
	if p.Flow == 0 || s.flows == nil {
		return window
	}
	f := s.flows.slot(p.Flow)
	gap := MaxQueue
	if f.id == p.Flow {
		// Refused offers still belong to the application clock. Congested
		// writers must not create a fictitious idle period and earn credit.
		gap = now.Sub(f.offered)
		f.offered = now
		credit := f.burstUntil.Sub(now)
		if gap > window {
			f.burstUntil = now.Add(min(MaxQueue, gap))
		}
		if !p.draining {
			window = max(window, credit)
		}
	}
	if gap < window || p.draining || window == MaxQueue {
		return window
	}
	if float64(size) < s.mean {
		// Budget for one typical packet and a maximum-size packet
		// straddling the boundary. The writer still charges every byte.
		quantum := time.Duration((s.mean + float64(FrameOverhead+MaxPayload)) / capacity * float64(time.Second))
		return min(MaxQueue, window+quantum)
	}
	return window
}

func (p *Plan) affinityWindow() time.Duration {
	low, high := p.Paths[0].RTT, p.Paths[0].RTT
	for _, v := range p.Paths {
		low = min(low, v.RTT)
		high = max(high, v.RTT+2*v.Jitter)
	}
	// After a full local queue and the propagation skew have elapsed,
	// the previous packet no longer constrains this path decision.
	return MaxQueue + time.Duration((high-low)*float64(time.Millisecond)/2)
}

func (p *Plan) eligible(v Sample) bool {
	return !v.Late && v.Queue < queueBudgetMS && (!isTCP(v.Name) || v.Name == p.Primary)
}

func (s *Pacer) remember(p *Plan, now time.Time, path string) {
	if s.flows == nil {
		s.flows = new(flowTable)
	}
	f := s.flows.slot(p.Flow)
	if f.id != p.Flow {
		*f = flowlet{binding: binding{id: p.Flow, path: path, last: now}, offered: now}
		return
	}
	// A single spill starts a measurement interval. Only a subsequent
	// assignment after that interval can move the binding.
	if !p.bound(f, now, p.affinityWindow()) {
		f.binding = binding{id: p.Flow, path: path, last: now}
		return
	}
	f.last = now
	if f.path != path && f.spill.IsZero() {
		f.spill = now
	}
}

// Reconsider an active binding only after the writer has actually
// overflowed and enough time has elapsed to observe its response.
func (p *Plan) bound(f *flowlet, now time.Time, lifetime time.Duration) bool {
	if now.Sub(f.last) >= lifetime {
		return false
	}
	for _, v := range p.Paths {
		if v.Name == f.path {
			return p.eligible(v) && (f.spill.IsZero() || now.Sub(f.spill) < v.ResponseBudget())
		}
	}
	return false
}

func (s *Pacer) stickyPath(p *Plan, now time.Time) string {
	if p.Flow == 0 || len(p.Paths) < 2 {
		return ""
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
	if s.demand > 0 && s.demand <= p.Paths[0].rate() {
		return p.Primary
	}
	// For a new saturated flow, minimize the projected active-flow count
	// per unit of useful capacity. The selector order breaks exact ties.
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
	for i, v := range p.Paths {
		if isTCP(v.Name) || !p.eligible(v) {
			continue
		}
		projected := v.rate() * (1 - v.Loss) / float64(active[i]+1)
		if projected > share {
			share, best = projected, v.Name
		}
	}
	return best
}
