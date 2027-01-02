package route

import "time"

func (p *Plan) shardCounts(size int, slots [maxPaths]int, available int) (int, int) {
	limit, common, widest := 0, MaxPayload, 0
	for i, v := range p.Paths {
		if slots[i] > 0 {
			n := v.ShardLimit()
			if limit == 0 {
				limit = n
			}
			common = min(common, n)
			widest = max(widest, n)
		}
	}
	if available == 0 {
		return 1, 1
	}
	// Keep data admissible on a wide standby even if the primary or
	// a repair destination needs more shards than there are free slots.
	if limit*available < size {
		limit = widest
	}
	return (size + limit - 1) / limit, (size + common - 1) / common
}

// Decide which writers can start in time before picking the shard width.
// A wide but busy primary must not force a second MTU layout attempt.
// Returns per-path free slots, cached reservation indices (-1 when unseen),
// and total available slots.
func (s *Pacer) writerSlots(paths []Sample, free func(string) int, admission time.Time, mice bool) (slots, pathSlots [maxPaths]int, available int) {
	limit := admission
	if mice {
		limit = admission.Add(MaxQueue)
	}
	for i := range paths {
		n := len(Batch{})
		if free != nil {
			n = free(paths[i].Name)
		}
		slots[i] = n
		pathSlots[i] = -1
		available += max(0, n)
	}
	// Only a reservation beyond the deadline can exclude a writer. Scan
	// the ledger once, probing the matching index first to avoid O(P^2)
	// string comparisons in steady state.
	if len(paths) > 1 {
		for i := range &s.paths {
			r := &s.paths[i]
			if r.name == "" {
				continue
			}
			idx := -1
			if i < len(paths) && pathSlots[i] < 0 && paths[i].Name == r.name {
				idx = i
			} else {
				for j := range paths {
					if pathSlots[j] < 0 && paths[j].Name == r.name {
						idx = j
						break
					}
				}
			}
			if idx < 0 {
				continue
			}
			pathSlots[idx] = i
			if r.next.After(limit) {
				available -= max(0, slots[idx])
				slots[idx] = 0
			}
		}
	}
	return slots, pathSlots, available
}

func (p *Plan) limitDrainRate(demand float64) {
	if !p.draining || demand <= 0 {
		return
	}
	// Leave room for the shared queue to drain without raising a negotiated limit.
	target := demand * .96
	if p.Ceiling == 0 || target < p.Ceiling {
		p.Ceiling = target
	}
}

// capacity includes every live path. Only paths with short queues can
// contribute spare bandwidth for repairs.
func (p *Plan) capacity() (capacity, spare float64) {
	for i := range p.Paths {
		v := &p.Paths[i]
		rate := v.rate()
		capacity += rate
		if v.Queue < 20 {
			spare += rate
		}
	}
	if p.Ceiling > 0 {
		capacity = min(capacity, p.Ceiling)
		spare = min(spare, p.Ceiling)
	}
	return capacity, spare
}

func (p *Plan) shedRepairs(seq uint64, payload int, demand, spare float64) bool {
	// Retain protection for two out of three groups on a rising RTT.
	if p.Cautious && seq%3 == 0 {
		return true
	}
	wireBytes := p.frames() * (p.shardSize(payload) + FrameOverhead)
	protectedRate := demand * float64(wireBytes) / float64(payload+FrameOverhead)
	return protectedRate > spare
}

const shortQueue = time.Duration(cleanJitterMS * float64(time.Millisecond))

func (s *Pacer) admissionWindow(size int, capacity float64, draining, dense bool) time.Duration {
	// Continuous parallel traffic needs only one scheduling quantum.
	// flowWindow can still extend it for a measured application burst.
	if dense {
		return shortQueue
	}
	if draining {
		return 8 * time.Millisecond
	}
	if s.demand <= capacity {
		return MaxQueue
	}
	// Keep about one inter-datagram interval buffered during overload.
	gap := time.Duration(float64(size) / s.demand * float64(time.Second))
	return min(MaxQueue, max(shortQueue, gap))
}

// AdmissionDelay is a hint for a packet source that can apply backpressure,
// such as a TUN reader. Wait for the least busy path to fit inside even the
// short overload window. This reserves nothing and never bypasses Schedule.
func (s *Pacer) AdmissionDelay(p Plan, now time.Time) time.Duration {
	if len(p.Paths) == 0 {
		return 0
	}
	earliest := MaxQueue
	for i := range p.Paths {
		wait := time.Duration(0)
		for _, v := range &s.paths {
			if v.name == p.Paths[i].Name {
				wait = v.next.Sub(now)
				break
			}
		}
		earliest = min(earliest, wait)
		if earliest <= 0 {
			break
		}
	}
	if p.Ceiling > 0 {
		earliest = max(earliest, s.global.Sub(now))
	}
	return min(MaxQueue, max(0, earliest-4*time.Millisecond))
}
