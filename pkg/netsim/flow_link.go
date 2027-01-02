package netsim

import (
	"container/heap"
	"math"
	"math/rand/v2"
	"time"

	"losute/pkg/route"
)

// A timestamp and an insertion index form a total order, including when
// multiple flows enqueue on the same physical FIFO at one clock tick.
type flowEvent struct {
	at    time.Time
	order uint64
	fn    func()
}

type flowClock struct {
	events []flowEvent
	order  uint64
}

func (c *flowClock) Len() int { return len(c.events) }

func (c *flowClock) Less(i, j int) bool {
	a, b := c.events[i], c.events[j]
	return a.at.Before(b.at) || a.at.Equal(b.at) && a.order < b.order
}

func (c *flowClock) Swap(i, j int) { c.events[i], c.events[j] = c.events[j], c.events[i] }

func (c *flowClock) Push(v any) { c.events = append(c.events, v.(flowEvent)) }

func (c *flowClock) Pop() any {
	i := len(c.events) - 1
	ev := c.events[i]
	c.events[i] = flowEvent{}
	c.events = c.events[:i]
	return ev
}

func (c *flowClock) add(at time.Time, fn func()) {
	c.order++
	heap.Push(c, flowEvent{at, c.order, fn})
}

func (c *flowClock) runBefore(limit time.Time) {
	for c.Len() > 0 && (limit.IsZero() || c.events[0].at.Before(limit)) {
		heap.Pop(c).(flowEvent).fn()
	}
}

// Queue in bytes, not predicted departure timestamps. Backlogged frames
// see the capacity in force when they reach the head of the FIFO.
type flowFIFO struct {
	busyUntil  time.Time
	bytes      int
	head, tail *queuedFrame
}

type queuedFrame struct {
	size  int
	cross *competitor
	p     *flowPipe
	pkt   route.Packet
	app   flowPacket
	seq   uint64
	next  *queuedFrame
}

func (q *flowFIFO) wait(at time.Time, rate float64) time.Duration {
	if rate <= 0 {
		return 0
	}
	return max(0, q.busyUntil.Sub(at)) + seconds(float64(q.bytes*8)/(rate*1e6))
}

func (q *flowFIFO) start(s *flowSim, at time.Time) {
	if q.busyUntil.After(at) {
		return
	}
	for q.head != nil {
		frame := q.head
		q.head = frame.next
		if q.head == nil {
			q.tail = nil
		}
		size := frame.size
		q.bytes -= size
		spec := frame.p.instant(at)
		if spec.CapMbps <= 0 {
			frame.complete(s, at, true)
			continue
		}
		s.report.MaxQMs = max(s.report.MaxQMs, millis(at.Sub(frame.pkt.At)))
		tx := max(time.Nanosecond, seconds(float64(size*8)/(spec.CapMbps*1e6)))
		done := at.Add(tx)
		q.busyUntil = done
		s.propagate(frame, done)
		s.clock.add(done, func() { q.start(s, done) })
		return
	}
}

type flowPipe struct {
	start, refill    time.Time
	tokens           float64
	cadence          route.FeedbackClock
	spec             FlowLink
	local            flowFIFO
	fifo             *flowFIFO
	rng, probes      *rand.Rand
	rx               route.Receiver
	ctrl             route.Controller
	base, sample     route.Sample
	ordered, updated time.Time
	inBurst          bool
	seq              uint64
	sent             int
}

func newFlowPipe(spec FlowLink, seed uint64) *flowPipe {
	v := route.Sample{Name: spec.Name, Up: spec.CapMbps > 0, RTT: 2 * spec.BaseOWDMs, MinRTT: 2 * spec.BaseOWDMs, Rate: route.InitialRate, ShardBytes: spec.MTU}
	if v.ShardBytes == 0 {
		v.ShardBytes = 1414
	}
	return &flowPipe{spec: spec, base: v, sample: v, rng: rand.New(rand.NewPCG(seed, 1)), probes: rand.New(rand.NewPCG(seed, 2))}
}

func (p *flowPipe) probe(at time.Time) route.Sample {
	v := &p.base
	l := p.instant(at)
	v.Up = l.CapMbps > 0
	v.ShardBytes = l.MTU
	if v.Up {
		revOWD := l.ReverseOWDMs
		if revOWD <= 0 {
			revOWD = l.BaseOWDMs
		}
		rtt := l.BaseOWDMs + revOWD + millis(p.fifo.wait(at, l.CapMbps)) + p.probes.Float64()*l.JitterMs
		if p.probes.Float64() < l.SpikeProb {
			rtt += l.SpikeMs
		}
		v.MinRTT = min(v.MinRTT, rtt)
		v.Jitter = .8*v.Jitter + .2*math.Abs(v.RTT-rtt)
		v.RTT = .75*v.RTT + .25*rtt
	}
	return *v
}

func (p *flowPipe) loss(spec FlowLink) bool {
	prob := p.spec.BurstEnter
	if p.inBurst {
		prob = p.spec.BurstStay
	}
	p.inBurst = p.rng.Float64() < prob
	return p.rng.Float64() < spec.RandomLoss || p.inBurst
}

func (s *flowSim) transmit(p *flowPipe, pkt route.Packet, app flowPacket) {
	spec := p.instant(pkt.At)
	size := len(pkt.Frame) + route.Overhead
	if pkt.At.Before(s.end) {
		s.wire += size
		p.sent += size
	}
	p.ctrl.Sent(pkt.At, len(pkt.Frame))
	p.seq++
	if !p.allow(pkt.At, size) {
		return
	}
	s.enqueue(&queuedFrame{p: p, pkt: pkt, app: app, seq: p.seq, size: size}, spec)
}

func (s *flowSim) enqueue(f *queuedFrame, spec FlowLink) {
	q := f.p.fifo
	at := f.pkt.At
	if spec.CapMbps <= 0 || ((!spec.IsTCP || f.cross != nil) && spec.MaxQueueMs > 0 && q.wait(at, spec.CapMbps) > delayMS(spec.MaxQueueMs)) {
		f.complete(s, at.Add(delayMS(spec.BaseOWDMs)), true)
		return
	}
	if q.tail == nil {
		q.head = f
	} else {
		q.tail.next = f
	}
	q.tail = f
	q.bytes += f.size
	if !at.Before(q.busyUntil) {
		q.start(s, at)
	}
}

// Erasures occur after service. A dropped radio frame has already
// consumed bandwidth, whereas overflow before serialization has not.
func (s *flowSim) propagate(f *queuedFrame, done time.Time) {
	p := f.p
	pkt, app, seq := f.pkt, f.app, f.seq
	spec := p.instant(done)
	lost := p.loss(spec)
	jitter := p.rng.Float64() * spec.JitterMs / 4
	if p.rng.Float64() < spec.SpikeProb {
		jitter += spec.SpikeMs
	}
	arrival := done.Add(delayMS(spec.BaseOWDMs + jitter))
	if f.cross != nil {
		f.complete(s, arrival, lost)
		return
	}
	if spec.IsTCP {
		// Ordered-stream model, not a second congestion controller. A loss
		// costs one extra round trip and holds back subsequent reads.
		if lost {
			arrival = arrival.Add(delayMS(2 * spec.BaseOWDMs))
		}
		if arrival.Before(p.ordered) {
			arrival = p.ordered
		}
		p.ordered = arrival
	} else if lost {
		return
	}
	s.clock.add(arrival, func() { s.receive(p, pkt, app, seq, arrival) })
}
