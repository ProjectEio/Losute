package netsim

import (
	"time"

	"losute/pkg/route"
)

// NodeStats belongs to the transmitting node, including the second hop of
// relayed data. WireBytes counts attempted writes before the bottleneck.
type NodeStats struct {
	UplinkKbps, WireBytes, SharedDrops, Forwarded int
	QueueMS                                       float64
	Guard                                         bool
}

type StressStats struct {
	SharedDrops, Stalls, GuardWindows, Rejected, Forwarded, MissingReports int
}

type sharedUplink struct {
	next time.Time
}

// Serialize all paths leaving a node in reservation order. Reject tail
// drops without consuming a slot. This queue is outside the path pacer.
const uplinkQueue = 80 * time.Millisecond

func (q *sharedUplink) admit(at time.Time, size, kbps int) (time.Time, bool) {
	if kbps == 0 {
		q.next = time.Time{}
		return at, true
	}
	start := at
	if q.next.After(start) {
		start = q.next
	}
	end := start.Add(time.Duration(float64(size) * float64(time.Second) / (float64(kbps) * 125)))
	if end.Sub(at) > uplinkQueue {
		return at, false
	}
	q.next = end
	return end, true
}

func (l *Lab) uplinkLimit(i int) int {
	v := l.Config.UplinkKbps
	phase := l.Seconds % 20
	var capacity int
	switch l.Config.Scenario {
	case "shared":
		capacity = [...]int{1600, 370, 220, 540, 1200}[phase/4]
	case "chaos":
		if phase < 16 {
			capacity = [...]int{820, 210, 400, 165, 1200, 285, 500, 340}[(phase/2+i)%8]
		}
	}
	if capacity > 0 && (v == 0 || capacity < v) {
		return capacity
	}
	return v
}

func (l *Lab) impairment(p *LinkProfile, edge string, j int) {
	phase := l.Seconds % 20
	switch l.Config.Scenario {
	case "shared":
		p.RandomLoss = .026
	case "chain":
		chainImpairment(p, edge, j, phase)
	case "handover":
		handoverImpairment(p, edge, phase)
	case "blackhole":
		p.PayloadBlackhole = phase >= 2 && phase < 14 && (edge == "AD" || (edge == "AB" && j == 0))
	case "roaming":
		// Switch address families, force TCP, then restore dual-stack.
		v6 := j == 0 || j == 2
		p.Down = (phase >= 3 && phase < 7 && v6) || (phase >= 7 && phase < 14 && !v6)
		p.BlockUDP = phase >= 9 && phase < 14
		p.RandomLoss = .015
		if phase < 16 {
			p.OutagePeriod, p.OutageLength = 1300*ms, 65*ms
		}
	case "feedback":
		p.RandomLoss, p.ReorderProb = .025, .1
		p.Jitter = 18 * ms
	case "chaos":
		if phase >= 16 {
			return
		}
		p.Down = (phase >= 6 && phase < 9 && (j == 0 || j == 2)) || (phase == 11 && edge[1] == 'D')
		p.BlockUDP = phase == 9 || phase == 10
		p.PayloadBlackhole = phase >= 2 && phase < 6 && edge == "AD"
		p.BandwidthBps = [...]float64{7000, 49000, 12000, 98000}[(phase/2+j)%4]
		p.BurstEnterProb, p.BurstStayProb = .035, .68
		p.ReorderProb, p.DuplicateProb = .13, .05
		p.SpikeProb, p.SpikeDelay = .04, 108*ms
		p.Jitter = time.Duration(10+8*((phase+j)%4)) * ms
		p.WaveAmp = time.Duration(10+15*((phase/2+j)%4)) * ms
		p.OutagePeriod, p.OutageLength = 1750*ms, 90*ms
	}
}

func chainImpairment(p *LinkProfile, edge string, j, phase int) {
	// Force three different transports, break the middle edge,
	// restore a shortcut, then restore the full set of links.
	if phase >= 16 {
		return
	}
	switch edge {
	case "AB":
		p.Down = j != 1
	case "BC":
		p.Down = j != 2 || phase >= 8 && phase < 11
	case "CD":
		p.Down = j != 0
	case "AC":
		p.Down = phase < 11 || j != 1
	default:
		p.Down = true
	}
}

func handoverImpairment(p *LinkProfile, edge string, phase int) {
	// AD must go through B, then C. Neither is available in [10,12).
	// Bring B back before restoring the direct path.
	switch edge {
	case "AD":
		p.Down = phase < 16
	case "BD":
		p.Down = phase >= 5 && phase < 12
	case "CD":
		p.Down = phase < 5 || (phase >= 10 && phase < 16)
	}
}

func suppressFeedback(at time.Time, scene string, j int) bool {
	phase := at.Unix() % 20
	switch scene {
	case "feedback":
		return phase >= 3 && phase < 9 || phase >= 9 && phase < 16 && (at.UnixMilli()/167+int64(j))%3 != 0
	case "chaos":
		return phase >= 12 && phase < 14 && j%2 == 0
	}
	return false
}

func (l *Lab) observe(at time.Time) {
	var pressure [4]route.Pressure
	for _, e := range l.Edges {
		for j, v := range e.Samples {
			pressure[e.lastSource[j]].Add(at, v)
		}
	}
	for i := range l.guards {
		l.guards[i].Observe(pressure[i])
		active := l.guards[i].Active(at)
		l.Nodes[i].Guard = active
		if active {
			l.Stress.GuardWindows++
		}
	}
}

// Failed paths continue to get occasional data-sized control probes.
// As with regular pings, these are excluded from application TX estimates.
func (l *Lab) checkStalled(at time.Time) {
	for _, e := range l.Edges {
		for j := range e.controls {
			frame := e.controls[j].CheckSize(at)
			if frame == 0 {
				continue
			}
			src := e.lastSource[j]
			size := frame + route.Overhead
			ready, ok := l.uplinks[src].admit(at, size, l.Nodes[src].UplinkKbps)
			if !ok {
				continue
			}
			out := e.paths[j].evaluateAt(size, j < 2, ready)
			if !out.dropped {
				reply := ready.Add(2 * out.delay)
				if reply.Sub(at) <= 300*ms {
					e.checkReply[j] = reply
				}
			}
		}
	}
}
