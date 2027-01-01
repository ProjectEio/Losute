package direct

import (
	"math"
	"math/bits"
	"time"

	"losute/pkg/route"
)

const (
	kindPing   byte = 1
	kindPong   byte = 2
	kindData   byte = 3
	kindSync   byte = 4
	kindAck    byte = 5
	kindBye    byte = 6
	dataHeader      = 1 + 8 + 8 // kind, packet sequence and send time
)
const interval = 150 * time.Millisecond

type measurements struct {
	pending map[uint64]probeFlight
	seq     uint64
	last    time.Time
	sample  route.Sample
	history uint64
	depth   int
}

type probeFlight struct {
	sent   time.Time
	padded bool
}

func (m *measurements) record(ok bool) {
	const width = 40
	m.depth = min(width, m.depth+1)
	m.history = (m.history << 1) & ((1 << width) - 1)
	if !ok {
		m.history |= 1
	}
	m.sample.Loss = float64(bits.OnesCount64(m.history)) / float64(m.depth)
	// Intersect adjacent bits until the longest run of losses vanishes.
	m.sample.Burst = 0
	for losses := m.history; losses != 0; losses &= losses << 1 {
		m.sample.Burst++
	}
}
func (m *measurements) pong(seq uint64, now time.Time) bool {
	probe, ok := m.pending[seq]
	if !ok {
		return false
	}
	delete(m.pending, seq)
	m.last = now
	// A loopback exchange can complete in the same clock tick. Reserve
	// zero for "no RTT measured" even on coarse host clocks.
	rtt := float64(max(time.Microsecond, now.Sub(probe.sent))) / float64(time.Millisecond)
	v := &m.sample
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

func padPing(ping []byte, frameBytes int) []byte {
	if n := dataHeader + frameBytes - len(ping); n > 0 {
		ping = append(ping, make([]byte, n)...)
	}
	return ping
}

func pingAnnouncement(data []byte) []byte {
	if len(data) < 9+reportSize {
		return nil
	}
	raw := data[9+reportSize:]
	n := linkSize(raw)
	if n > len(raw) {
		return nil
	}
	return raw[:n]
}

func (m *measurements) probeTimeout() time.Duration {
	return time.Duration(min(1800, max(300, 3*m.sample.RTT+4*m.sample.Jitter))) * time.Millisecond
}

func (m *measurements) ping(now time.Time, padded bool) uint64 {
	timeout := m.probeTimeout()
	for seq, probe := range m.pending {
		if now.Sub(probe.sent) > timeout {
			delete(m.pending, seq)
			// A failed full-size check confirms the existing payload
			// outage. Counting it again as ordinary heartbeat loss
			// suppresses recovery even after a successful check.
			if !probe.padded {
				m.record(false)
			}
		}
	}
	if now.Sub(m.last) > timeout+interval {
		m.sample.Up = false
	}
	m.seq++
	m.pending[m.seq] = probeFlight{sent: now, padded: padded}
	return m.seq
}
