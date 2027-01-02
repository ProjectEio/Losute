package netsim

import (
	"time"

	"losute/pkg/netsim/internal/event"
	"losute/pkg/route"
)

type flowSim struct {
	demand                    route.ChannelDemand
	warmup                    bool
	start, end                time.Time
	clock                     event.Clock
	multi, fec                bool
	pipes                     []*flowPipe
	links                     map[string]*flowPipe
	shared                    map[int]*flowFIFO
	pacer                     route.Pacer
	picker                    route.Selector
	sbd                       route.SharedBottleneck
	decoder                   route.Decoder
	guard                     route.UplinkGuard
	batch                     route.Batch
	plan                      route.Plan
	seq                       uint64
	meta                      map[uint64]flowPacket
	flows                     map[uint32]uint64
	high                      map[uint32]uint64
	report                    FlowReport
	wire, delivered, rejected int
	delays, mice              []float64
	miceSent, voiceSent       int
	voice                     []float64
	cross                     []*competitor
}

type flowPacket struct {
	at   time.Time
	flow uint32
	seq  uint64
	mice bool
}

// RunFlowSim executes a deterministic packet-level discrete-event simulation
// directly against Losute's production route.Receiver, route.Controller,
// route.Pacer, route.Selector, route.Decoder, and route.UplinkGuard.
func RunFlowSim(name string, phases []FlowPhase, multi, fecEnabled bool, seed uint64) FlowReport {
	return RunFlowSimWithCross(name, phases, nil, multi, fecEnabled, seed)
}

// RunFlowSimWithCross executes RunFlowSim with optional competing external
// TCP CUBIC or UDP cross-traffic sharing a physical FIFO queue.
func RunFlowSimWithCross(name string, phases []FlowPhase, cross *FlowCrossTraffic, multi, fecEnabled bool, seed uint64) FlowReport {
	s := flowSim{start: time.Unix(1000, 0), multi: multi, fec: fecEnabled, meta: make(map[uint64]flowPacket), flows: make(map[uint32]uint64), high: make(map[uint32]uint64),
		links: make(map[string]*flowPipe), shared: make(map[int]*flowFIFO)}
	s.report.Name = name
	s.report.DurationSec = phases[len(phases)-1].UntilSec
	s.end = s.start.Add(seconds(s.report.DurationSec))
	for i, spec := range phases[0].Links {
		p := newFlowPipe(spec, seed+uint64(i))
		p.start = s.start
		s.links[spec.Name] = p
		if spec.ChannelSetup == 0 || route.NetworkOf(spec.Name) == spec.Name {
			s.pipes = append(s.pipes, p)
		}
	}
	s.configure(phases[0])
	s.choose(s.start)
	s.competition(cross)
	s.report.CapAvgMbps = capacityIntegral(phases) / s.report.DurationSec
	for _, p := range s.pipes {
		s.startFeedback(p, s.start)
		if p.spec.ChannelSetup > 0 {
			p.width = 1
			s.warmup = true
		}
	}
	begin := s.start
	for _, phase := range phases {
		s.clock.RunBefore(begin)
		s.configure(phase)
		until := s.start.Add(seconds(phase.UntilSec))
		s.media(phase.Traffic, begin, until)
		s.offer(phase.Traffic, begin, until)
		s.clock.RunBefore(until)
		s.report.PhaseBytes = append(s.report.PhaseBytes, s.delivered)
		begin = until
	}
	// Drain in-flight work for loss and latency. Never credit a delivery
	// after the measurement period to the in-window throughput.
	s.clock.RunBefore(time.Time{})
	return s.result()
}

func seconds(v float64) time.Duration { return time.Duration(v * float64(time.Second)) }

func delayMS(v float64) time.Duration { return time.Duration(v * float64(time.Millisecond)) }

func millis(v time.Duration) float64 { return float64(v) / float64(time.Millisecond) }

func (s *flowSim) configure(ph FlowPhase) {
	for _, spec := range ph.Links {
		p := s.links[spec.Name]
		if spec.MTU == 0 {
			spec.MTU = 1414
		}
		p.spec = spec
		p.fifo = &p.local
		if id := spec.SharedGroup; id != 0 {
			if s.shared[id] == nil {
				s.shared[id] = new(flowFIFO)
			}
			p.fifo = s.shared[id]
		}
	}
}

func (s *flowSim) offer(t FlowTraffic, begin, end time.Time) {
	bulk, mice := begin, begin
	if t.OfferMbps <= 0 {
		bulk = end
	}
	if t.MiceHz <= 0 {
		mice = end
	}
	if t.BulkBytes <= 0 {
		t.BulkBytes = 1200
	}
	if t.MiceBytes <= 0 {
		t.MiceBytes = 80
	}
	big, small := make([]byte, t.BulkBytes), make([]byte, t.MiceBytes)
	keepalive := make([]byte, 80)
	var n uint64
	for bulk.Before(end) || mice.Before(end) {
		if mice.Before(bulk) {
			s.miceSent++
			s.send(flowPacket{mice, 1, 0, true}, small)
			mice = mice.Add(max(time.Nanosecond, seconds(1/t.MiceHz)))
		} else {
			flows := uint64(max(1, t.BulkFlows))
			rate, remain := t.offeredAt(bulk.Sub(begin))
			if rate <= 0 {
				bulk = bulk.Add(remain)
				continue
			}
			off := rate < t.OfferMbps
			payload := big
			if off {
				payload = keepalive
				s.miceSent++
			}
			s.send(flowPacket{bulk, uint32(100 + n%flows), 0, off}, payload)
			n++
			bulk = bulk.Add(max(time.Nanosecond, min(remain, seconds(float64(8*len(payload))/(rate*1e6)))))
		}
	}
}
