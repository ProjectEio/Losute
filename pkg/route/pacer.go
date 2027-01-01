package route

import (
	"errors"
	"time"
)

var ErrBusy = errors.New("发送排队超过时限")

const MaxQueue = 32 * time.Millisecond
const FrameOverhead = header + Overhead
const Overhead = 84 // AEAD, control header and estimated IP/transport headers

type Packet struct {
	Path         string
	Frame        []byte
	At, Deadline time.Time
}

// A peer has at most four transports (UDP/TCP over IPv4/IPv6). Keep the
// reservations by path name even if the selector temporarily hides one.
type reservation struct {
	name string
	next time.Time
}
type Pacer struct {
	paths        [4]reservation
	global       time.Time
	lastCap      float64
	demand       float64
	window, last time.Time
	bytes        int
}

// Account for offered bytes, including rejected updates. Averaging over
// a short interval prevents a burst in one scheduler tick from looking
// like a sustained multi-gigabit flow.
func (s *Pacer) observe(now time.Time, size int) {
	if s.window.IsZero() || now.Sub(s.last) > 500*time.Millisecond {
		s.window, s.bytes, s.demand = now, 0, 0
	}
	if dt := now.Sub(s.window); dt >= 100*time.Millisecond {
		rate := float64(s.bytes) / dt.Seconds()
		if s.demand == 0 {
			s.demand = rate
		} else {
			s.demand = .6*s.demand + .4*rate
		}
		s.window, s.bytes = now, 0
	}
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
	minData := (len(data) + maxShardBytes - 1) / maxShardBytes
	// Read each writer capacity once. A full set of writers cannot admit
	// a smaller code either, so avoid building two rejected drafts.
	var slots [4]int
	if freeSlots == nil {
		for i := range slots {
			slots[i] = len(Batch{})
		}
	} else {
		available := 0
		for i := range p.Paths {
			slots[i] = freeSlots(p.Paths[i].Name)
			available += max(0, slots[i])
		}
		if available < minData {
			return nil, ErrBusy
		}
		if available < p.K {
			p.dropRedundancy()
		}
	}
	p.K = max(p.K, minData)
	var capacity, spare float64
	for i := range p.Paths {
		v := &p.Paths[i]
		capacity += v.rate()
		if v.Queue < 20 {
			spare += v.rate()
		}
	}
	// A shared queue can still grow with all redundancy disabled.
	// Briefly reduce offered load and shed stale updates before the
	// physical bottleneck. Never raise a negotiated limit.
	if p.draining && s.demand > 0 {
		target := s.demand * .96
		if p.Ceiling == 0 || target < p.Ceiling {
			p.Ceiling = target
		}
	}
	if p.Ceiling > 0 {
		capacity = min(capacity, p.Ceiling)
		spare = min(spare, p.Ceiling)
	}
	// Charge headers on each shard and reserve space for fresh datagrams.
	bytes := p.frames() * (p.shardSize(len(data)) + FrameOverhead)
	primary := &p.Paths[0]
	// Retain protection for two out of three groups on a rising RTT.
	// A stronger shared-queue signal already disabled repairs in Apply.
	if p.Cautious && seq%3 == 0 || s.demand*float64(bytes)/float64(size) > spare*.86 ||
		(s.demand > primary.rate()*.5 && primary.Jitter < 10) {
		p.dropRedundancy()
		p.K = minData
	}
	admission := now.Add(MaxQueue)
	if p.draining {
		admission = now.Add(8 * time.Millisecond)
	} else if s.demand > capacity {
		// Keep about one inter-datagram interval buffered during overload.
		gap := time.Duration(float64(size) / s.demand * float64(time.Second))
		admission = now.Add(min(MaxQueue, max(6*time.Millisecond, gap)))
	}
	packets, err := s.schedule(batch, &p, now, admission, seq, data, slots)
	if errors.Is(err, ErrBusy) && p.K > minData {
		p.dropRedundancy()
		p.K = minData
		return s.schedule(batch, &p, now, admission, seq, data, slots)
	}
	return packets, err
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
