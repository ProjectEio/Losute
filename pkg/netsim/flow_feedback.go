package netsim

import (
	"time"

	"losute/pkg/route"
)

func (s *flowSim) startFeedback(p *flowPipe, now time.Time) {
	first := now.Add(p.interval(route.ReportInterval))
	s.clock.Add(first, func() { s.feedback(p, first) })
}

func (s *flowSim) requestChannel(p *flowPipe, now time.Time) {
	next := s.links[route.ChannelName(p.spec.Name, p.width+1)]
	ready := now.Add(p.spec.ChannelSetup)
	if next == nil || next.spec.ChannelSetup <= 0 || !ready.Before(s.end) {
		return
	}
	p.width++
	s.clock.Add(ready, func() {
		next.sample = next.probe(ready)
		s.pipes = append(s.pipes, next)
		s.startFeedback(next, ready)
		s.choose(ready)
	})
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
	next := at.Add(p.interval(p.cadence.Next(base, report, s.multi && len(s.pipes) > 1)))
	s.clock.Add(next, func() { s.feedback(p, next) })
	// A report reaches the sender only after traversing the reverse link.
	l := p.instant(at)
	revOWD := l.ReverseOWDMs
	if revOWD <= 0 {
		revOWD = l.BaseOWDMs
	}
	ready := at.Add(delayMS(revOWD + l.FeedbackDelayMs + p.probes.Float64()*l.JitterMs))
	lost := l.FeedbackLoss > 0 && p.probes.Float64() < l.FeedbackLoss
	s.clock.Add(ready, func() {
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
		if !lost && p.width >= 2 && !s.guard.Active(ready) && s.pacer.ExpandChannels(s.plan, p.spec.Name, p.width, ready) {
			s.requestChannel(p, ready)
		}
	})
}
