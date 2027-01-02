package netsim

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"losute/pkg/route"
)

// FlowLink describes one physical transport path in a packet-level simulation.
// Paths with the same positive SharedGroup contend for a single FIFO queue
// (modeling IPv4+IPv6 sharing one cellular radio or ISP uplink).
type FlowLink struct {
	Name         string
	CapMbps      float64
	MaxQueueMs   float64
	BaseOWDMs    float64
	ReverseOWDMs float64 // optional reverse-path propagation OWD (defaults to BaseOWDMs when 0)
	JitterMs     float64
	SpikeProb    float64
	SpikeMs      float64
	RandomLoss   float64
	BurstEnter   float64
	BurstStay    float64
	IsTCP        bool
	SharedGroup  int
	MTU          int

	// Zero-queue Token-Bucket carrier policer (hard throttle without queuing).
	PolicerMbps    float64
	PolicerBurstKB float64

	// Continuous high-volatility wave & radio handover physics.
	WaveAmpMbps    float64
	WavePeriodSec  float64
	OWDWaveAmpMs   float64
	HandoverEveryS float64
	HandoverDurMs  float64
	MicrowaveBurst bool

	// Reverse-path feedback report channel impairment.
	FeedbackDelayMs float64
	FeedbackLoss    float64
	ReportInterval  time.Duration
}

// FlowTraffic describes offered bulk, interactive (mice/VoIP), cloud-gaming
// video frame bursts, and ON-OFF app-limited workloads.
type FlowTraffic struct {
	OfferMbps float64
	BulkFlows int
	BulkBytes int
	MiceHz    float64
	MiceBytes int

	VoIPHz    float64
	VoIPBytes int

	VideoFPS       float64
	VideoPFrameKB  float64
	VideoIFrameKB  float64
	VideoIFrameSec float64

	OnSec            float64
	OffSec           float64
	OffKeepaliveKbps float64
}

// FlowCrossTraffic configures external competing traffic (TCP CUBIC or UDP)
// contending for the same physical FIFO queue on LinkIndex.
type FlowCrossTraffic struct {
	LinkIndex  int
	CubicFlows int
	UDPConstM  float64
	UDPBurstM  float64
}

// FlowPhase specifies link conditions and traffic until UntilSec.
type FlowPhase struct {
	UntilSec float64
	Links    []FlowLink
	Traffic  FlowTraffic
}

// FlowReport summarizes packet-level end-to-end, efficiency, fairness,
// multipath, and QoS metrics.
type FlowReport struct {
	Name                     string
	DurationSec              float64
	GoodputMbps              float64
	WireMbps                 float64
	CapAvgMbps               float64
	UtilPct                  float64
	WireEffPct               float64
	Power                    float64
	PacerDropPct             float64
	E2ELossPct               float64
	Recovered                int
	OOOPct                   float64
	MaxOOOGap                int
	P50Ms                    float64
	P95Ms                    float64
	P99Ms                    float64
	MaxQMs                   float64
	MiceDropPct              float64
	MiceP95Ms                float64
	CrossMbps                float64
	JainFair                 float64
	PathShares               string
	Sent                     int
	Delivered                int
	PhaseBytes               []int
	VoiceDropPct, VoiceP95Ms float64
}

type flowSim struct {
	start, end                time.Time
	clock                     flowClock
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
		s.pipes = append(s.pipes, p)
		s.links[spec.Name] = p
	}
	s.configure(phases[0])
	s.choose(s.start)
	s.competition(cross)
	s.report.CapAvgMbps = capacityIntegral(phases) / s.report.DurationSec
	for _, p := range s.pipes {
		first := s.start.Add(p.interval(route.ReportInterval))
		s.clock.add(first, func() { s.feedback(p, first) })
	}
	begin := s.start
	for _, phase := range phases {
		s.clock.runBefore(begin)
		s.configure(phase)
		until := s.start.Add(seconds(phase.UntilSec))
		s.media(phase.Traffic, begin, until)
		s.offer(phase.Traffic, begin, until)
		s.clock.runBefore(until)
		s.report.PhaseBytes = append(s.report.PhaseBytes, s.delivered)
		begin = until
	}
	// Drain in-flight work for loss and latency. Never credit a delivery
	// after the measurement period to the in-window throughput.
	s.clock.runBefore(time.Time{})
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

func (s *flowSim) choose(now time.Time) {
	var pressure route.Pressure
	samples := make([]route.Sample, len(s.pipes))
	for i, p := range s.pipes {
		samples[i] = p.sample
		pressure.Add(p.updated, p.sample)
	}
	s.guard.Observe(pressure)
	s.sbd.Observe(now, samples)
	s.plan = s.picker.ChooseAt(samples, s.multi, s.fec, now)
	s.sbd.Apply(&s.plan)
}

func (s *flowSim) feedback(p *flowPipe, at time.Time) {
	if !at.Before(s.end) {
		return
	}
	report := p.rx.Snapshot(at)
	base := p.probe(at)
	next := at.Add(p.interval(p.cadence.Next(base, report)))
	s.clock.add(next, func() { s.feedback(p, next) })
	// A report reaches the sender only after traversing the reverse link.
	l := p.instant(at)
	revOWD := l.ReverseOWDMs
	if revOWD <= 0 {
		revOWD = l.BaseOWDMs
	}
	ready := at.Add(delayMS(revOWD + l.FeedbackDelayMs + p.probes.Float64()*l.JitterMs))
	lost := l.FeedbackLoss > 0 && p.probes.Float64() < l.FeedbackLoss
	s.clock.add(ready, func() {
		if !at.After(p.updated) {
			return
		}
		p.updated = at
		if lost {
			p.sample = p.ctrl.Tick(ready, base)
		} else {
			p.sample = p.ctrl.Feedback(ready, base, report, 0)
		}
		s.choose(ready)
	})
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

func (s *flowSim) send(app flowPacket, payload []byte) {
	s.clock.runBefore(app.at.Add(time.Nanosecond))
	s.emit(app, payload)
}

func (s *flowSim) emit(app flowPacket, payload []byte) {
	s.report.Sent++
	s.seq++
	s.flows[app.flow]++
	app.seq = s.flows[app.flow]
	plan := s.guard.Apply(app.at, s.plan)
	plan.Flow = app.flow
	packets, err := s.pacer.ScheduleInto(&s.batch, plan, app.at, s.seq, payload, nil)
	if err != nil {
		s.rejected++
		if p := s.links[plan.Primary]; p != nil {
			p.ctrl.NoteBusy()
		}
		return
	}
	s.meta[s.seq] = app
	for _, pkt := range packets {
		p := s.links[pkt.Path]
		// The scheduler reuses descriptors, but frame storage is immutable.
		s.clock.add(pkt.At, func() { s.transmit(p, pkt, app) })
	}
}

func (s *flowSim) receive(p *flowPipe, pkt route.Packet, app flowPacket, seq uint64, at time.Time) {
	p.rx.Observe(seq, pkt.At.UnixMicro(), len(pkt.Frame)+route.Overhead, at)
	dgram := s.decoder.Take(pkt.Frame)
	if len(dgram.Data) > 0 {
		s.recordDelivery(dgram, app, at)
		dgram.Release()
	}
	for {
		extra, ok := s.decoder.DrainRecovered()
		if !ok {
			return
		}
		s.recordDelivery(extra, app, at)
		extra.Release()
	}
}

func (s *flowSim) recordDelivery(dgram route.Datagram, fallback flowPacket, at time.Time) {
	app := fallback
	if dgram.Seq != 0 {
		if orig, ok := s.meta[dgram.Seq]; ok {
			app = orig
			delete(s.meta, dgram.Seq)
		}
	}
	r := &s.report
	r.Delivered++
	r.Recovered += dgram.Recovered
	if at.Before(s.end) {
		s.delivered += len(dgram.Data)
	}
	delay := millis(at.Sub(app.at))
	s.delays = append(s.delays, delay)
	if app.mice {
		s.mice = append(s.mice, delay)
	}
	if app.flow == voiceFlow {
		s.voice = append(s.voice, delay)
	}
	if prev := s.high[app.flow]; prev > app.seq {
		r.OOOPct++
		r.MaxOOOGap = max(r.MaxOOOGap, int(prev-app.seq))
	} else {
		s.high[app.flow] = app.seq
	}
}

func (s *flowSim) result() FlowReport {
	r := s.report
	slices.Sort(s.delays)
	slices.Sort(s.mice)
	slices.Sort(s.voice)
	pct := func(a []float64, q float64) float64 {
		if len(a) == 0 {
			return 0
		}
		return a[int(math.Ceil(float64(len(a))*q))-1]
	}
	var shares []string
	for _, p := range s.pipes {
		shares = append(shares, fmt.Sprintf("%s:%.0f%%", p.spec.Name, 100*float64(p.sent)/float64(max(1, s.wire))))
	}
	for i := len(r.PhaseBytes) - 1; i > 0; i-- {
		r.PhaseBytes[i] -= r.PhaseBytes[i-1]
	}
	r.PathShares = strings.Join(shares, "/")
	r.GoodputMbps = float64(s.delivered) * 8 / r.DurationSec / 1e6
	r.WireMbps = float64(s.wire) * 8 / r.DurationSec / 1e6
	r.PacerDropPct = 100 * float64(s.rejected) / float64(max(1, r.Sent))
	r.E2ELossPct = 100 * float64(r.Sent-r.Delivered) / float64(max(1, r.Sent))
	r.OOOPct = 100 * r.OOOPct / float64(max(1, r.Delivered))
	r.MiceDropPct = 100 * float64(s.miceSent-len(s.mice)) / float64(max(1, s.miceSent))
	r.P50Ms, r.P95Ms, r.MiceP95Ms = pct(s.delays, .5), pct(s.delays, .95), pct(s.mice, .95)
	r.P99Ms = pct(s.delays, .99)
	r.VoiceP95Ms = pct(s.voice, .95)
	r.VoiceDropPct = 100 * float64(s.voiceSent-len(s.voice)) / float64(max(1, s.voiceSent))
	r.UtilPct = 100 * r.GoodputMbps / max(.01, r.CapAvgMbps)
	r.WireEffPct = 100 * r.GoodputMbps / max(.01, r.WireMbps)
	r.Power = r.GoodputMbps / max(1, r.P95Ms)
	r.CrossMbps, r.JainFair = s.fairness(r.GoodputMbps)
	return r
}
