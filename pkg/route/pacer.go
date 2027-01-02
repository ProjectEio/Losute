package route

import (
	"errors"
	"time"
)

var ErrBusy = errors.New("发送排队超过时限")

// Bound ICE agents, writers and offer entries per peer, independent of load.
const MaxChannels = 8

const MaxPaths = MaxChannels * len(names)

const maxPaths = MaxPaths

const MaxQueue = 32 * time.Millisecond

const FrameOverhead = header + Overhead

const Overhead = 84 // AEAD, control header and estimated IP/transport headers

type Packet struct {
	Path         string
	Frame        []byte
	At, Deadline time.Time
	Priority     bool // due immediately, with serialization charged above queued data
	Stream       bool // mandatory fragment of an ordered TCP segment
	Repairable   bool // uncapped, single-datagram stream on a UDP carrier
}

// Keep reservations by channel even if the selector temporarily hides one.
type reservation struct {
	name string
	next time.Time
}

type Pacer struct {
	paths [maxPaths]reservation
	// Plan order is usually stable. A hint is valid only while its name matches.
	writers           [maxPaths]uint8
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
	for i := range &s.paths {
		if s.paths[i].name == name {
			return i
		}
	}
	// Only a newly discovered path needs an expired reservation.
	free := -1
	for i := range &s.paths {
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
	dense := len(p.Paths) > 1 && denseSample(s.demand)
	window := s.admissionWindow(size, capacity, p.draining, dense)
	window, mice := s.flowWindow(&p, now, size, capacity, window)
	admission := now.Add(window)
	var slots [maxPaths]int
	available := s.writerSlots(p.Paths, freeSlots, admission, mice, &slots)
	minData, protected := p.shardCounts(len(data), &slots, available)
	// Admission can select a different MTU when the primary queue is
	// full. Account for the actual mandatory layout, including padding.
	if minData > 1 {
		wire := minData * ((len(data)+minData-1)/minData + FrameOverhead)
		s.bytes += wire - size
		size = wire
	}
	if available < minData {
		return nil, ErrBusy
	}
	// A split datagram already reserves independent transmission times
	// for its shards. Serializing them again behind a single local clock
	// would transfer the delay of one writer to all the others.
	if dense && p.pacing.backlogged && minData == 1 {
		spare = s.paceParallel(&p, size, capacity, spare)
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
	packets, err := s.commit(batch, &p, now, admission, seq, data, &slots, minData, mice)
	if err == nil {
		s.accepted += size
		if p.stream {
			p.markStream(packets)
		}
		if p.Flow != 0 {
			f := s.remember(&p, now, packets[0].Path)
			f.wait = packets[0].At.Sub(now)
			for i := 1; i < p.K; i++ {
				f.wait = max(f.wait, packets[i].At.Sub(now))
			}
		}
		if useWindow {
			packets = s.windowRepairs(packets, p, now, admission, slots, seq, data, spare)
		}
	}
	return packets, err
}

func (p *Plan) markStream(packets []Packet) {
	for i := range p.K {
		packets[i].Stream = true
	}
	packets[0].Repairable = p.K == 1 && !isTCP(p.Primary) && !p.Paths[0].limited &&
		p.Ceiling == 0 && !p.draining && !p.Brake
}

func (s *Pacer) commit(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte, slots *[maxPaths]int, minData int, mice bool) ([]Packet, error) {
	if (!mice || p.stream) && len(p.Paths) == 1 && p.K == minData && p.M == 0 && p.Ceiling == 0 && p.Paths[0].Name == p.Primary {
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
