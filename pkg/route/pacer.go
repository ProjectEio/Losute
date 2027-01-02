package route

import (
	"errors"
	"time"
)

var ErrBusy = errors.New("发送排队超过时限")

// Each transport can maintain a second, independently negotiated socket.
const MaxPaths = 2 * len(names)
const maxPaths = MaxPaths
const MaxQueue = 32 * time.Millisecond
const FrameOverhead = header + Overhead
const Overhead = 84 // AEAD, control header and estimated IP/transport headers

type Packet struct {
	Path         string
	Frame        []byte
	At, Deadline time.Time
}

// Keep reservations by channel even if the selector temporarily hides one.
type reservation struct {
	name string
	next time.Time
}

type Pacer struct {
	paths             [maxPaths]reservation
	flows             *flowTable
	winFEC            *windowEncoder
	admitted          float64
	accepted, packets int
	mean              float64
	global            time.Time
	lastCap           float64
	demand            float64
	window, last      time.Time
	bytes             int
}

// Account for offered bytes, including rejected updates. Averaging over
// a short interval prevents a burst in one scheduler tick from looking
// like a sustained multi-gigabit flow.
func (s *Pacer) observe(now time.Time, size int) {
	if s.window.IsZero() || now.Sub(s.last) > 500*time.Millisecond {
		s.window, s.bytes, s.demand, s.admitted, s.accepted, s.packets, s.mean = now, 0, 0, 0, 0, 0, 0
	}
	if dt := now.Sub(s.window); dt >= 100*time.Millisecond {
		rate := float64(s.bytes) / dt.Seconds()
		if s.demand == 0 {
			s.demand = rate
		} else {
			s.demand = .6*s.demand + .4*rate
		}
		s.admitted = float64(s.accepted) / dt.Seconds()
		s.mean = float64(s.bytes) / float64(max(1, s.packets))
		s.window, s.bytes, s.packets, s.accepted = now, 0, 0, 0
	}
	s.packets++
	s.bytes += size
	s.last = now
}

func (s *Pacer) slot(name string, now time.Time) int {
	for i := range s.paths {
		if s.paths[i].name == name {
			return i
		}
	}
	// Only a newly discovered path needs an expired reservation.
	free := -1
	for i := range s.paths {
		next := s.paths[i].next
		if !next.After(now) && (free < 0 || next.Before(s.paths[free].next)) {
			free = i
		}
	}
	return free
}

// Batch holds the descriptors for one datagram, its parity and copies.
// The next call reuses the descriptors. Queued Packet values keep ownership
// of their own immutable frame bytes.
type Batch [3 * maxShards]Packet

// Schedule returns independent packet descriptors without writer limits.
func (s *Pacer) Schedule(p Plan, now time.Time, seq uint64, data []byte) ([]Packet, error) {
	return s.ScheduleInto(nil, p, now, seq, data, nil)
}

// ScheduleInto minimizes predicted arrival including serialization and
// pacing. The data shards are admitted atomically. Repairs are expendable.
func (s *Pacer) ScheduleInto(batch *Batch, p Plan, now time.Time, seq uint64, data []byte, freeSlots func(string) int) ([]Packet, error) {
	if len(p.Paths) == 0 || len(p.Paths) > len(s.paths) || !p.valid(seq, data) {
		return nil, ErrFrame
	}
	size := len(data) + FrameOverhead
	s.observe(now, size)
	p.limitDrainRate(s.admitted)
	capacity, spare := p.capacity()
	window := s.admissionWindow(size, capacity, p.draining)
	window, mice := s.flowWindow(&p, now, size, capacity, window)
	admission := now.Add(window)
	slots, available := s.writerSlots(p.Paths, freeSlots, admission, mice)
	minData, protected := p.shardCounts(len(data), slots, available)
	if available < minData {
		return nil, ErrBusy
	}
	// Window repairs protect intact datagrams, so only the original
	// needs mandatory admission. All protection shares the same ledger.
	primary := p.Paths[0]
	useWindow := p.WindowFEC && (p.M > 0 || p.Duplicate) && minData == 1 &&
		!p.Brake && !p.draining && !primary.tailDrop && primary.Queue < 4 &&
		len(data)+2 <= primary.ShardLimit()
	if useWindow {
		p.dropRedundancy()
	}
	if p.M > 0 || p.Duplicate {
		p.K = max(p.K, protected)
	}
	if available < p.K {
		p.dropRedundancy()
	}
	p.K = max(p.K, minData)
	if (p.K > minData || p.M != 0 || p.Duplicate) && p.shedRepairs(seq, len(data), s.admitted, spare) {
		p.dropRedundancy()
		p.K = minData
	}
	packets, err := s.commit(batch, &p, now, admission, seq, data, slots, minData, mice)
	if err == nil {
		s.accepted += size
		if p.Flow != 0 {
			s.remember(&p, now, packets[0].Path)
		}
		if useWindow {
			packets = s.windowRepairs(packets, p, now, admission, slots, seq, data, spare)
		}
	}
	return packets, err
}

func (s *Pacer) commit(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte, slots [maxPaths]int, minData int, mice bool) ([]Packet, error) {
	if !mice && len(p.Paths) == 1 && p.K == minData && p.M == 0 && p.Ceiling == 0 && p.Paths[0].Name == p.Primary {
		return s.singleWriter(batch, p, now, admission, seq, data)
	}
	packets, err := s.scheduleFor(batch, p, now, admission, seq, data, slots, mice)
	// Only optional protection can be discarded after admission.
	if errors.Is(err, ErrBusy) && p.K > minData {
		p.dropRedundancy()
		p.K = minData
		return s.scheduleFor(batch, p, now, admission, seq, data, slots, mice)
	}
	return packets, err
}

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
func (s *Pacer) writerSlots(paths []Sample, free func(string) int, admission time.Time, mice bool) (slots [maxPaths]int, available int) {
	limit := admission
	if mice {
		limit = admission.Add(MaxQueue)
	}
	for i := range paths {
		n := len(Batch{})
		if free != nil {
			n = free(paths[i].Name)
		}
		if len(paths) > 1 {
			for _, r := range s.paths {
				if r.name == paths[i].Name && r.next.After(limit) {
					n = 0
					break
				}
			}
		}
		slots[i] = n
		available += max(0, n)
	}
	return slots, available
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

func (s *Pacer) admissionWindow(size int, capacity float64, draining bool) time.Duration {
	if draining {
		return 8 * time.Millisecond
	}
	if s.demand <= capacity {
		return MaxQueue
	}
	// Keep about one inter-datagram interval buffered during overload.
	gap := time.Duration(float64(size) / s.demand * float64(time.Second))
	return min(MaxQueue, max(6*time.Millisecond, gap))
}

func (v *Sample) rate() float64 {
	if v.Rate <= 0 {
		return InitialRate
	}
	return v.Rate
}

func (p Plan) frames() int {
	if p.Duplicate {
		return 2*p.K + p.M
	}
	return p.K + p.M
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
		for _, v := range s.paths {
			if v.name == p.Paths[i].Name {
				wait = v.next.Sub(now)
				break
			}
		}
		earliest = min(earliest, wait)
	}
	if p.Ceiling > 0 {
		earliest = max(earliest, s.global.Sub(now))
	}
	return min(MaxQueue, max(0, earliest-4*time.Millisecond))
}
