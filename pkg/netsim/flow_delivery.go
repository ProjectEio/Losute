package netsim

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"losute/pkg/route"
)

func (s *flowSim) send(app flowPacket, payload []byte) {
	s.clock.RunBefore(app.at.Add(time.Nanosecond))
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
	if s.warmup && s.demand.Observe(plan, app.at) {
		s.warmup = false
		for _, base := range s.pipes {
			if base.width == 1 {
				s.requestChannel(base, app.at)
			}
		}
	}
	s.meta[s.seq] = app
	for _, pkt := range packets {
		p := s.links[pkt.Path]
		// The scheduler reuses descriptors, but frame storage is immutable.
		s.clock.Add(pkt.At, func() { s.transmit(p, pkt, app) })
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
