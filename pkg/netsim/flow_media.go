package netsim

import (
	"math"
	"time"

	"losute/pkg/route"
)

const (
	voiceFlow = 2
	videoFlow = 3
)

func (t FlowTraffic) offeredAt(elapsed time.Duration) (float64, time.Duration) {
	if t.OnSec <= 0 || t.OffSec <= 0 {
		return t.OfferMbps, math.MaxInt64
	}
	period := seconds(t.OnSec + t.OffSec)
	pos := elapsed % period
	if pos < seconds(t.OnSec) {
		return t.OfferMbps, seconds(t.OnSec) - pos
	}
	return t.OffKeepaliveKbps / 1000, period - pos
}

func (s *flowSim) media(t FlowTraffic, begin, end time.Time) {
	if t.VoIPHz > 0 {
		voice := make([]byte, max(1, t.VoIPBytes))
		for i := 0; ; i++ {
			at := begin.Add(seconds(float64(i) / t.VoIPHz))
			if !at.Before(end) {
				break
			}
			s.clock.Add(at, func() {
				s.voiceSent++
				s.emit(flowPacket{at: at, flow: voiceFlow}, voice)
			})
		}
	}
	if t.VideoFPS <= 0 {
		return
	}
	interval := max(1, int(math.Round(t.VideoFPS*t.VideoIFrameSec)))
	chunk := make([]byte, 1200)
	for i := 0; ; i++ {
		at := begin.Add(seconds(float64(i) / t.VideoFPS))
		if !at.Before(end) {
			return
		}
		kb := t.VideoPFrameKB
		if i%interval == 0 && t.VideoIFrameKB > 0 {
			kb = t.VideoIFrameKB
		}
		s.clock.Add(at, func() {
			for left := int(kb * 1000); left > 0; left -= len(chunk) {
				s.emit(flowPacket{at: at, flow: videoFlow}, chunk[:min(left, len(chunk))])
			}
		})
	}
}

func (p *flowPipe) instant(at time.Time) FlowLink {
	l := p.spec
	capMbps, owd, extra := simInstantLink(l, at.Sub(p.start).Seconds())
	l.CapMbps, l.BaseOWDMs = capMbps, owd
	l.RandomLoss = 1 - (1-l.RandomLoss)*(1-extra)
	return l
}

func (p *flowPipe) interval(period time.Duration) time.Duration {
	if p.spec.ReportInterval > 0 {
		return p.spec.ReportInterval
	}
	return period
}

func (p *flowPipe) allow(at time.Time, size int) bool {
	l := p.spec
	if l.PolicerMbps <= 0 {
		return true
	}
	burst := max(float64(route.MaxPayload+route.FrameOverhead), l.PolicerBurstKB*1000)
	if p.refill.IsZero() {
		p.tokens = burst
	} else {
		p.tokens = min(burst, p.tokens+at.Sub(p.refill).Seconds()*l.PolicerMbps*1e6/8)
	}
	p.refill = at
	if float64(size) > p.tokens {
		return false
	}
	p.tokens -= float64(size)
	return true
}

// Integrate available service once per physical bottleneck, including
// outages. The estimate is diagnostic and never enters route selection.
func capacityIntegral(phases []FlowPhase) float64 {
	var sum, begin float64
	for _, phase := range phases {
		seen := make(map[int]bool)
		for _, l := range phase.Links {
			if l.SharedGroup > 0 && seen[l.SharedGroup] {
				continue
			}
			seen[l.SharedGroup] = true
			steps := max(1, int(math.Ceil((phase.UntilSec-begin)*1000)))
			dt := (phase.UntilSec - begin) / float64(steps)
			for i := range steps {
				bw, _, _ := simInstantLink(l, begin+(float64(i)+.5)*dt)
				if l.PolicerMbps > 0 {
					bw = min(bw, l.PolicerMbps)
				}
				sum += bw * dt
			}
		}
		begin = phase.UntilSec
	}
	return sum
}
