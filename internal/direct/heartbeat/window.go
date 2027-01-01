// Package heartbeat tracks acknowledged round trips on one authenticated path.
package heartbeat

import (
	"math"
	"math/bits"
	"time"

	"losute/pkg/route"
)

const Interval = 150 * time.Millisecond

func New(now time.Time, initial route.Sample) Window {
	return Window{pending: make(map[uint64]flight), Last: now, Sample: initial}
}

type Window struct {
	pending           map[uint64]flight
	seq, acknowledged uint64
	Last              time.Time
	Sample            route.Sample
	history           uint64
	depth             int
}

type flight struct {
	sent   time.Time
	padded bool
}

func (m *Window) record(ok bool) {
	const width = 40
	m.depth = min(width, m.depth+1)
	m.history = (m.history << 1) & ((1 << width) - 1)
	if !ok {
		m.history |= 1
	}
	m.Sample.Loss = float64(bits.OnesCount64(m.history)) / float64(m.depth)
	// Intersect adjacent bits until the longest run of losses vanishes.
	m.Sample.Burst = 0
	for losses := m.history; losses != 0; losses &= losses << 1 {
		m.Sample.Burst++
	}
}
func (m *Window) Pong(seq uint64, now time.Time) bool {
	probe, ok := m.pending[seq]
	if !ok {
		return false
	}
	delete(m.pending, seq)
	m.Last = now
	if seq > m.acknowledged {
		m.acknowledged = seq
		m.Sample.Late = false
	}
	// A loopback exchange can complete in the same clock tick. Reserve
	// zero for "no RTT measured" even on coarse host clocks.
	rtt := float64(max(time.Microsecond, now.Sub(probe.sent))) / float64(time.Millisecond)
	v := &m.Sample
	if v.RTT == 0 {
		v.RTT = rtt
		v.MinRTT = rtt
	}
	v.MinRTT = min(v.MinRTT, rtt)
	v.Jitter = .8*v.Jitter + .2*math.Abs(v.RTT-rtt)
	v.RTT = .75*v.RTT + .25*rtt
	v.Up = true
	m.record(true)
	return true
}

func (m *Window) Timeout() time.Duration {
	return time.Duration(min(1800, max(300, 3*m.Sample.RTT+4*m.Sample.Jitter))) * time.Millisecond
}

func (m *Window) Ping(now time.Time, padded bool) uint64 {
	timeout := m.Timeout()
	// Only unanswered requests sent after the last reply matter. A full-size
	// delivery check is accounted for by the payload controller separately.
	budget := time.Duration((m.Sample.RTT + 4*m.Sample.Jitter) * float64(time.Millisecond))
	m.Sample.Late = false
	for seq, probe := range m.pending {
		age := now.Sub(probe.sent)
		if !probe.padded && m.acknowledged != 0 && seq > m.acknowledged && age > budget {
			m.Sample.Late = true
		}
		if age > timeout {
			delete(m.pending, seq)
			// A failed full-size check confirms the existing payload
			// outage. Counting it again as ordinary heartbeat loss
			// suppresses recovery even after a successful check.
			if !probe.padded {
				m.record(false)
			}
		}
	}
	if now.Sub(m.Last) > timeout+Interval {
		m.Sample.Up, m.Sample.Late = false, false
	}
	m.seq++
	m.pending[m.seq] = flight{sent: now, padded: padded}
	return m.seq
}
