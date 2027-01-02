// Package heartbeat tracks acknowledged round trips on one authenticated path.
package heartbeat

import (
	"math"
	"math/bits"
	"time"

	"losute/pkg/route"
)

const (
	Interval             = route.ReportInterval
	ModerateIdleInterval = 450 * time.Millisecond
	IdleInterval         = 750 * time.Millisecond
	growthInterval       = route.MinReportInterval
	maxTimeout           = 1800 * time.Millisecond
	// Include both endpoints of the response window and one delayed tick.
	flightSlots = uint64(maxTimeout/growthInterval) + 2
)

func New(now time.Time, initial route.Sample) Window {
	return Window{start: now, Last: now, Sample: initial}
}

type Window struct {
	pending                    [flightSlots]flight
	seq, retired, acknowledged uint64
	start                      time.Time
	Last                       time.Time
	Sample                     route.Sample
	history                    uint64
	depth                      int
	clock                      route.FeedbackClock
	period                     time.Duration
	lastData, idleSince        time.Time
	idleMin                    float64
}

type flight struct {
	sent            time.Duration // elapsed since the start of this path
	padded, waiting bool
}

func (m *Window) FeedbackInterval(f route.Report) time.Duration {
	next := m.clock.Next(m.Sample, f)
	m.period = next
	return next
}

// FeedbackIntervalFor relaxes idle heartbeat cadence in large mesh rooms
// (saving up to 80% idle control traffic at 254 nodes) while preserving
// crisp 50-150ms feedback for active peers and small rooms.
func (m *Window) FeedbackIntervalFor(now time.Time, f route.Report, peerCount int) time.Duration {
	next := m.clock.Next(m.Sample, f)
	if peerCount > 8 && f.Delivery == 0 && m.Sample.Up && !m.Sample.Late &&
		!m.lastData.IsZero() && now.Sub(m.lastData) >= route.PathIdle ||
		peerCount > 8 && f.Delivery == 0 && m.Sample.Up && !m.Sample.Late &&
			m.lastData.IsZero() && now.Sub(m.start) >= route.PathIdle {
		if peerCount > 32 {
			next = IdleInterval
		} else {
			next = ModerateIdleInterval
		}
	}
	m.period = next
	return next
}

// Written marks a successful data transmission. Only a sustained idle
// period can justify raising the propagation floor on an established path.
func (m *Window) Written(at time.Time) {
	m.lastData = at
	m.idleSince = time.Time{}
}

// RefreshMinRTT applies a PROBE_RTT-calibrated minimum RTT floor confirmed
// by the congestion controller during continuous-traffic route handovers (D3).
func (m *Window) RefreshMinRTT(minRTT float64) {
	if minRTT > 0 && m.Sample.Up {
		m.Sample.MinRTT = minRTT
		m.idleSince = time.Time{}
	}
}

func (m *Window) observeMinimum(now time.Time, rtt float64) {
	v := &m.Sample
	if v.MinRTT == 0 || rtt < v.MinRTT {
		v.MinRTT = rtt
	}
	if now.Sub(m.lastData) < route.PathIdle {
		return
	}
	if m.idleSince.IsZero() {
		m.idleSince, m.idleMin = now, rtt
		return
	}
	m.idleMin = min(m.idleMin, rtt)
	if now.Sub(m.idleSince) >= route.PathIdle {
		v.MinRTT = m.idleMin
		m.idleSince = time.Time{}
	}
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
	if seq <= m.retired || seq > m.seq {
		return false
	}
	f := &m.pending[seq%flightSlots]
	elapsed := now.Sub(m.start) - f.sent
	if !f.waiting || elapsed > maxTimeout {
		return false
	}
	f.waiting = false
	m.record(true)
	// A reordered reply accounts for its own delivery. It cannot bring
	// back a path that has since gone silent or clear a newer warning.
	if seq <= m.acknowledged {
		return true
	}
	m.Last, m.acknowledged = now, seq
	m.Sample.Late = false
	// A loopback exchange can complete in the same clock tick. Reserve
	// zero for "no RTT measured" even on coarse host clocks.
	rtt := float64(max(time.Microsecond, elapsed)) / float64(time.Millisecond)
	v := &m.Sample
	if v.RTT == 0 || !v.Up {
		v.RTT, v.MinRTT, v.Jitter = rtt, rtt, 0
	}
	m.observeMinimum(now, rtt)
	v.Jitter = .8*v.Jitter + .2*math.Abs(v.RTT-rtt)
	v.RTT = .75*v.RTT + .25*rtt
	v.Up = true
	return true
}

func (m *Window) Timeout() time.Duration {
	budget := time.Duration((3*m.Sample.RTT + 4*m.Sample.Jitter) * float64(time.Millisecond))
	return min(maxTimeout, max(2*Interval, budget))
}

// Without a newer reply, a missing heartbeat could be the first sample of
// a slower path. Keep it matchable up to maxTimeout even after marking the
// path down. Otherwise a permanent delay increase can prevent all recovery.
func (m *Window) retire(now, timeout time.Duration) {
	for m.retired < m.seq {
		id := m.retired + 1
		f := &m.pending[id%flightSlots]
		if f.waiting {
			limit := timeout
			if id > m.acknowledged && !f.padded {
				limit = maxTimeout
			}
			if m.seq-m.retired < flightSlots && now-f.sent <= limit {
				break
			}
			if !f.padded {
				m.record(false)
			}
		}
		m.retired = id
	}
}

func (m *Window) late(now time.Duration) bool {
	if m.acknowledged == 0 {
		return false
	}
	for id := max(m.acknowledged, m.retired) + 1; id <= m.seq; id++ {
		if f := &m.pending[id%flightSlots]; !f.padded {
			return now-f.sent > m.Sample.ResponseBudget()
		}
	}
	return false
}

func (m *Window) Ping(now time.Time, padded bool) uint64 {
	timeout := m.Timeout()
	cadence := max(Interval, m.period)
	elapsed := now.Sub(m.start)
	m.retire(elapsed, timeout)
	if now.Sub(m.Last) > timeout+cadence {
		m.Sample.Up = false
	}
	m.Sample.Late = m.Sample.Up && m.late(elapsed)
	m.seq++
	m.pending[m.seq%flightSlots] = flight{sent: elapsed, padded: padded, waiting: true}
	return m.seq
}

// Unpad records that the writer sent the current ping without the refused
// payload check. Its reply and timeout count as normal heartbeat feedback.
func (m *Window) Unpad() {
	m.pending[m.seq%flightSlots].padded = false
}
