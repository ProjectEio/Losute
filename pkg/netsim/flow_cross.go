package netsim

import (
	"math"
	"time"
)

type simCubicFlow struct {
	cwnd     float64
	wMax     float64
	k        float64
	epochAt  time.Time
	ssthresh float64
	inflight int
}

func newSimCubic() *simCubicFlow {
	return &simCubicFlow{cwnd: 10, ssthresh: 1e6}
}

func (cf *simCubicFlow) onAck(now time.Time, rttSec float64) {
	if cf.inflight > 0 {
		cf.inflight--
	}
	if cf.cwnd < cf.ssthresh {
		cf.cwnd += 1.0
		return
	}
	if cf.epochAt.IsZero() {
		cf.epochAt = now
		cf.wMax = cf.cwnd
		cf.k = 0
	}
	t := now.Sub(cf.epochAt).Seconds()
	delta := t + rttSec - cf.k
	wTarget := 0.4*delta*delta*delta + cf.wMax
	cf.cwnd += min(.5, max(0, wTarget-cf.cwnd)/cf.cwnd)
	wEst := cf.wMax*0.7 + 3.0*0.3/1.7*(t/max(0.005, rttSec))
	if wEst > cf.cwnd {
		cf.cwnd = wEst
	}
}

func (cf *simCubicFlow) onLoss(now, sent time.Time) {
	if cf.inflight > 0 {
		cf.inflight--
	}
	if sent.Before(cf.epochAt) {
		return
	}
	cf.wMax = cf.cwnd
	cf.cwnd = max(2.0, cf.cwnd*0.7)
	cf.ssthresh = cf.cwnd
	cf.k = math.Cbrt(cf.wMax * 0.3 / 0.4)
	cf.epochAt = now
}

func simInstantLink(sp FlowLink, elapsed float64) (capMbps, owdMs, extraLoss float64) {
	capMbps = sp.CapMbps
	owdMs = sp.BaseOWDMs
	if capMbps <= 0 {
		return 0, owdMs, 0
	}
	if sp.HandoverEveryS > 0 {
		pos := math.Mod(elapsed, sp.HandoverEveryS)
		if pos > sp.HandoverEveryS-sp.HandoverDurMs/1000.0 {
			return 0, owdMs + 40, 1.0
		}
		if pos < 0.4 {
			owdMs += 35 * (1 - pos/0.4)
		}
	}
	if sp.WaveAmpMbps > 0 && sp.WavePeriodSec > 0 {
		capMbps = max(1.5, capMbps+sp.WaveAmpMbps*math.Sin(2*math.Pi*elapsed/sp.WavePeriodSec))
	}
	if sp.OWDWaveAmpMs > 0 && sp.WavePeriodSec > 0 {
		owdMs = max(3.0, owdMs+sp.OWDWaveAmpMs*math.Cos(2*math.Pi*elapsed/sp.WavePeriodSec))
	}
	if sp.MicrowaveBurst && math.Mod(elapsed*1000, 20.0) < 7.0 {
		extraLoss = 0.22
		owdMs += 14
	}
	return capMbps, owdMs, extraLoss
}

// Cross traffic uses the same serializer and tail-drop decision as user
// traffic. CUBIC is a window model with ACK clocks, without kernel TCP.
type competitor struct {
	cubic *simCubicFlow
	p     *flowPipe
	bytes int
}

func (s *flowSim) competition(c *FlowCrossTraffic) {
	if c == nil {
		return
	}
	p := s.pipes[c.LinkIndex]
	for range c.CubicFlows {
		f := &competitor{p: p, cubic: newSimCubic()}
		s.cross = append(s.cross, f)
		f.pump(s, s.start)
	}
	if c.UDPConstM > 0 || c.UDPBurstM > 0 {
		f := &competitor{p: p}
		s.cross = append(s.cross, f)
		f.udp(s, c, s.start)
	}
}

func (f *competitor) udp(s *flowSim, c *FlowCrossTraffic, at time.Time) {
	if !at.Before(s.end) {
		return
	}
	const epoch = 2 * time.Second
	rate := c.UDPConstM
	if (at.Sub(s.start)/epoch)%2 == 1 {
		rate += c.UDPBurstM
	}
	gap := epoch - at.Sub(s.start)%epoch
	if rate > 0 {
		f.submit(s, at, 1200)
		gap = min(gap, max(time.Nanosecond, seconds(1200*8/(rate*1e6))))
	}
	next := at.Add(gap)
	s.clock.add(next, func() { f.udp(s, c, next) })
}

func (f *competitor) pump(s *flowSim, at time.Time) {
	if !at.Before(s.end) {
		return
	}
	for float64(f.cubic.inflight) < f.cubic.cwnd {
		f.cubic.inflight++
		f.submit(s, at, 1460)
	}
}

func (f *competitor) submit(s *flowSim, at time.Time, size int) {
	frame := &queuedFrame{p: f.p, cross: f, size: size}
	frame.pkt.At = at
	s.enqueue(frame, f.p.instant(at))
}

func (f *queuedFrame) complete(s *flowSim, arrive time.Time, lost bool) {
	c := f.cross
	if c == nil {
		return
	}
	if !lost && arrive.Before(s.end) {
		c.bytes += f.size
	}
	if c.cubic == nil {
		return
	}
	ack := arrive.Add(delayMS(max(1, c.p.spec.BaseOWDMs)))
	s.clock.add(ack, func() {
		if lost {
			c.cubic.onLoss(ack, f.pkt.At)
		} else {
			c.cubic.onAck(ack, ack.Sub(f.pkt.At).Seconds())
		}
		c.pump(s, ack)
	})
}

func (s *flowSim) fairness(good float64) (float64, float64) {
	var cross float64
	squares := good * good
	for _, f := range s.cross {
		throughput := float64(f.bytes*8) / 1e6 / s.report.DurationSec
		cross += throughput
		squares += throughput * throughput
	}
	if len(s.cross) == 0 || squares == 0 {
		return 0, 0
	}
	return cross, (good + cross) * (good + cross) / (float64(1+len(s.cross)) * squares)
}
