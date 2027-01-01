package netsim

import (
	"math"
	"time"

	"losute/pkg/route"
)

const ms = time.Millisecond

func (l *Lab) profile(i, j int) LinkProfile {
	c := l.Config
	delay := []int{10, 21, 15, 17, 26, 13}[i] + []int{0, 6, 9, 14}[j]
	if (i == 1 || i == 3) && j == 0 {
		delay += 13
	}
	p := LinkProfile{BaseDelay: time.Duration(delay) * ms, Jitter: 5 * ms, WaveAmp: 6 * ms, WavePeriod: time.Duration(9+i+j) * time.Second}
	switch c.Scenario {
	case "clean":
		p.WaveAmp = 0
		p.Jitter = ms
	case "mixed":
		p.RandomLoss = []float64{.018, .032, .008, .015, .042, .025}[i]
		p.SpikeProb = .025
		p.SpikeDelay = 35 * ms
		p.DuplicateProb = .01
		p.ReorderProb = .025
	case "burst":
		p.BurstEnterProb = .044
		p.BurstStayProb = .72
		p.ReorderProb = .09
		p.DuplicateProb = .05
		p.SpikeProb = .05
		p.SpikeDelay = 100 * ms
		p.Jitter = 30 * ms
	case "switch":
		p.Down = j == l.Seconds/10%2
		p.RandomLoss = .018
	case "blocked":
		p.BlockUDP = true
	case "partition":
		p.Down = l.Edges[i].A == 0 && l.Edges[i].B == 3
	case "offline":
		p.Down = l.Edges[i].B == 3
	case "volatile":
		phase := (l.Seconds/4 + j) % 4
		p.BandwidthBps = []float64{9000, 36000, 14000, 80000}[phase]
		p.Jitter = time.Duration([]int{56, 8, 30, 4}[phase]) * ms
		p.WaveAmp = time.Duration([]int{90, 4, 36, 2}[phase]) * ms
		p.BurstEnterProb = []float64{.05, .01, .03, .002}[phase]
		p.BurstStayProb = .62
		p.Down = l.Seconds%11 == 1 && j == (l.Seconds/11)%4
	case "congested":
		if l.Seconds%20 >= 6 {
			p.BandwidthBps = 5400
			p.MaxQueueDelay = 115 * ms
			p.RandomLoss = .06
			p.WaveAmp = 75 * ms
		}
	}
	l.impairment(&p, l.Edges[i].ID, j)
	if c.Bandwidth > 0 {
		limit := float64(c.Bandwidth) * 125
		if p.BandwidthBps == 0 || p.BandwidthBps > limit {
			p.BandwidthBps = limit
		}
	}
	p.Jitter += time.Duration(c.Jitter) * ms
	p.RandomLoss = min(1, p.RandomLoss+float64(c.Loss)/100)
	return p
}

func probe(s *route.Sample, link *linkState, now time.Time, udp bool) {
	const count = 48
	var sum, dev float64
	var lost, burst, peak int
	var rtts [count]float64
	n := 0
	for j := range count {
		outcome := link.evaluateAt(40, udp, now.Add(time.Second*time.Duration(j)/count))
		if outcome.dropped {
			lost++
			burst++
			peak = max(peak, burst)
			continue
		}
		burst = 0
		rtt := float64(2*outcome.delay) / float64(ms)
		rtts[n] = rtt
		n++
		sum += rtt
	}
	s.Up = lost < count
	if !s.Up {
		s.Loss = 1
		s.RTT = 0
		return
	}
	mean := sum / float64(n)
	for _, v := range rtts[:n] {
		dev += math.Abs(mean - v)
	}
	s.Jitter = dev / float64(n)
	loss := float64(lost) / count
	if s.RTT != 0 {
		loss = s.Loss*.72 + loss*.28
	}
	if loss < .001 {
		loss = 0
	}
	s.Loss, s.Burst, s.RTT = loss, peak, mean
	if s.MinRTT == 0 || mean < s.MinRTT {
		s.MinRTT = mean
	}
}
