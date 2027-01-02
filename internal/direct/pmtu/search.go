// Package pmtu searches for the largest usable encrypted UDP datagram on a path.
package pmtu

import (
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// Probe actual encrypted datagrams, independently in each direction.
// Sizes here include UDP and the outer IP header. An ACK confirms a lower
// bound, never an interface MTU or a size learned from another transport.
const (
	udpHeader       = 8
	ipv4Header      = 20
	ipv6Header      = 40
	ipv4Floor       = 576
	ipv6Floor       = route.InitialMTU
	EthernetMTU     = 1500
	IPv4MinDatagram = ipv4Floor - ipv4Header - udpHeader
	// RFC 8899 probe count and raise interval. Heartbeats tick the search.
	mtuAttempts = 3
	mtuRaise    = 10 * time.Minute
	mtuConfirm  = 30 * time.Second
)

// Search belongs to a single writer. Its zero value disables probing.
type Search struct {
	envelope, floor             int
	low, high, target, attempts int
	token, epoch                uint64
	deadline, due, raise        time.Time
}

func New(ipv6 bool, overhead int, epoch uint64) Search {
	m := Search{floor: ipv4Floor, envelope: ipv4Header + udpHeader + overhead, epoch: epoch}
	if ipv6 {
		m.floor, m.envelope = ipv6Floor, ipv6Header+udpHeader+overhead
	}
	m.high = m.maximum()
	m.target = ipv6Floor
	return m
}

func (m *Search) Enabled() bool  { return m.envelope != 0 }
func (m *Search) Epoch() uint64  { return m.epoch }
func (m *Search) Confirmed() int { return m.low }
func (m *Search) Token() uint64  { return m.token }

// Reset discards the confirmed bound and revalidates the minimum.
func (m *Search) Reset(now time.Time) { m.shrink(m.maximum()+1, now) }

// TooLarge reports a failed plaintext write, excluding the outer headers.
func (m *Search) TooLarge(length int, now time.Time) { m.shrink(length+m.envelope, now) }

func (m *Search) maximum() int {
	return route.MaxPayload + route.ShardHeader + wire.DataHeader + m.envelope
}

// Limit is the maximum data shard payload, excluding all headers.
func (m *Search) Limit() int {
	if m.envelope == 0 {
		return 0
	}
	return m.PlainLimit() - wire.DataHeader - route.ShardHeader
}

// PlainLimit includes the protocol headers inside the encrypted datagram.
func (m *Search) PlainLimit() int {
	size := m.low
	if size == 0 {
		size = min(ipv6Floor, m.target)
	}
	return size - m.envelope
}

// The ordinary heartbeat has its own sequence, loss accounting and timeout.
// Never count failed size trials as missing heartbeat or data reports.
func (m *Search) Probe(now time.Time, timeout time.Duration) int {
	if m.envelope == 0 || now.Before(m.due) {
		return 0
	}
	if m.token != 0 {
		if now.Before(m.deadline) {
			return 0
		}
		m.token = 0
		if m.attempts >= mtuAttempts {
			m.Reject(now)
			if now.Before(m.due) {
				return 0
			}
		}
	}
	if m.low > 0 && !m.raise.IsZero() && !now.Before(m.raise) {
		m.high = m.maximum()
		m.raise = time.Time{}
		m.selectTarget(now)
		if now.Before(m.due) {
			return 0
		}
	}
	m.token = wire.RandomID()
	m.attempts++
	m.deadline = now.Add(max(time.Second, 2*timeout))
	return m.target - m.envelope
}

func (m *Search) Confirm(length int, token uint64, now time.Time) bool {
	if token == 0 || token != m.token || length+m.envelope != m.target || !now.Before(m.deadline) {
		return false
	}
	m.token, m.attempts = 0, 0
	m.low = m.target
	m.selectTarget(now)
	return true
}

func (m *Search) Reject(now time.Time) {
	if m.target <= m.low || m.low == 0 {
		// Even the established size failed. Re-confirm the floor before
		// trying anything larger. Do not spin if the floor itself fails.
		m.shrink(m.target, now)
		return
	}
	m.token, m.attempts = 0, 0
	m.high = m.target - 1
	// Above Ethernet MTU only a full virtual packet eliminates another
	// shard for maximum-sized traffic. Skip the intermediate probes.
	if m.low >= EthernetMTU {
		m.high = m.low
	}
	m.selectTarget(now)
}

func (m *Search) shrink(failed int, now time.Time) {
	m.low, m.attempts, m.token = 0, 0, 0
	m.high = max(m.floor, min(m.maximum(), failed-1))
	m.target = m.floor
	m.raise, m.due = time.Time{}, time.Time{}
	if failed <= m.floor {
		m.due = now.Add(mtuConfirm)
	}
}

func (m *Search) selectTarget(now time.Time) {
	m.due = time.Time{}
	switch {
	case m.low >= m.high:
		m.target = m.low
		m.due = now.Add(mtuConfirm)
		if m.raise.IsZero() {
			m.raise = now.Add(mtuRaise)
		}
	case m.high == m.maximum() && m.low < EthernetMTU:
		m.target = EthernetMTU
	case m.high == m.maximum():
		m.target = m.high
	default:
		m.target = m.low + (m.high-m.low+1)/2
	}
}
