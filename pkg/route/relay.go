package route

import (
	"math"
	"time"
)

// Leg carries cumulative cost and RTT in milliseconds. The wire tree
// stores individual edge values so shared paths are sent only once.
type Leg struct{ Cost, RTT float64 }

func (p Plan) Leg() Leg {
	if len(p.Paths) == 0 || p.Primary == "" {
		return Leg{}
	}
	v := p.Paths[0]
	return Leg{Cost: max(1, v.cost(math.Inf(1))), RTT: v.RTT}
}

func (l Leg) Through(next Leg) Leg {
	if l.Cost <= 0 || next.Cost <= 0 {
		return Leg{}
	}
	return Leg{l.Cost + next.Cost + HopPenalty, l.RTT + next.RTT}
}

// Charge a helper for sharing its links with existing traffic. Empty
// windows expire even when no new writes have updated the pacer.
func (s *Pacer) RelayLeg(p Plan, now time.Time) Leg {
	leg := p.Leg()
	if leg.Cost == 0 || now.Sub(s.last) > 500*time.Millisecond {
		return leg
	}
	v := p.Paths[0]
	// A busy link with both high loss and a queue should drain before
	// accepting extra relay traffic. Local direct packets still use it.
	if v.tailDrop || (v.Queue > 8 && v.Loss > .25) {
		return Leg{}
	}
	rate := v.rate()
	if p.Ceiling > 0 {
		rate = min(rate, p.Ceiling)
	}
	load := s.demand / rate
	// Do not keep switching away from a helper just because the
	// existing relay flow raised its demand. Validate against delivery.
	maxPenalty := 350.
	if v.Delivery > 0 && v.Queue < 4 && v.Loss < .01 && v.Jitter < 6 {
		maxPenalty = 10
	}
	leg.Cost += min(maxPenalty, max(0, load-.40)*800)
	return leg
}

const HopPenalty = 6

type Hop struct {
	Via string
	Leg
}

func (h Hop) Connect(id string, first, second Leg, previous string) Hop {
	if first.Cost <= 0 || second.Cost <= 0 || id == "" {
		return h
	}
	alt := Hop{id, first.Through(second)}
	if alt.BetterThan(h, previous) {
		return alt
	}
	return h
}

// Favor the active neighbor when the measured costs are close.
func (h Hop) BetterThan(other Hop, previous string) bool {
	if other.Via == "" {
		return true
	}
	score := func(v Hop) float64 {
		if v.Via == previous {
			return v.Cost * .9
		}
		return v.Cost
	}
	a, b := score(h), score(other)
	return a < b || a == b && h.Via < other.Via
}

// Prefer a direct link unless there is a substantial measured benefit.
// Requiring a larger gain to switch away than to stay avoids flapping.
func (h Hop) Prefer(direct Leg, previous string) Hop {
	if direct.Cost <= 0 || h.Via == "" {
		return h
	}
	margin := max(25., h.Cost*.30)
	if previous == h.Via {
		margin = max(10., h.Cost*.12)
	}
	// Both legs of an expensive detour can vary independently. Require
	// a larger advantage before sending an otherwise usable flow there.
	margin += .5 * max(0, h.Cost-60)
	if direct.Cost <= h.Cost+margin {
		return Hop{}
	}
	return h
}

// Control, current index, route length, path slots, sequence and the
// end-to-end AES-GCM nonce/tag for a single volunteer.
const (
	RelayOverhead    = 3 + 3 + 8 + 12 + 16
	maxRelayOverhead = max(RelayOverhead-3+LastSlot, 2+8+32+LastSlot-1)
)

func WireBytes(packets []Packet) int {
	size := 0
	for _, pkt := range packets {
		size += len(pkt.Frame) + Overhead
	}
	return size
}

// RelayBudget limits aggregate forwarding on one volunteer, including
// all redundant frames, using a smooth token bucket without long hard
// blackout cliffs when traffic transiently exceeds the configured rate.
type RelayBudget struct {
	at, blockedUntil time.Time
	tokens           float64
}

func (b *RelayBudget) refill(now time.Time, kbps int) (rate, burst float64) {
	rate = float64(kbps) * 125
	burst = max(4096., rate*.05)
	if b.at.IsZero() {
		b.tokens = burst
	} else if dt := now.Sub(b.at).Seconds(); dt > 0 {
		b.tokens = min(burst, b.tokens+dt*rate)
	}
	b.at = now
	return rate, burst
}

// SoftCap returns the steady byte/s limit for a positive kbps cap (0 if unlimited).
func (b *RelayBudget) SoftCap(kbps int) float64 {
	if kbps <= 0 {
		return 0
	}
	return float64(kbps) * 125
}

// Wait returns how long until size bytes can be admitted under kbps.
func (b *RelayBudget) Wait(now time.Time, size, kbps int) time.Duration {
	if kbps <= 0 || size <= 0 {
		return 0
	}
	rate, _ := b.refill(now, kbps)
	if b.tokens >= float64(size) {
		return 0
	}
	wait := time.Duration((float64(size) - b.tokens) / rate * float64(time.Second))
	return min(ReportInterval, max(time.Millisecond, wait))
}

func (b *RelayBudget) Take(now time.Time, size, kbps int) bool {
	if kbps == 0 {
		*b = RelayBudget{}
		return true
	}
	if kbps < 0 || size < 0 {
		return false
	}
	rate, _ := b.refill(now, kbps)
	if b.tokens < float64(size) {
		// Soft deficit pause: wait only until tokens refill for this frame
		// (bounded by one ReportInterval) instead of a 450ms hard blackout.
		deficit := time.Duration((float64(size) - b.tokens) / rate * float64(time.Second))
		b.blockedUntil = now.Add(min(ReportInterval, max(time.Millisecond, deficit)))
		return false
	}
	b.tokens -= float64(size)
	return true
}

func (b *RelayBudget) Blocked(now time.Time) bool { return now.Before(b.blockedUntil) }

const (
	RelayLoadPenalty   = 0.5  // cost added per active route above the fair-share threshold
	HopHysteresis      = 4.0  // cost bonus for keeping the previously selected first hop
	MaxRelayLoadCost   = 60.0 // upper bound on progressive overload pricing
	mildOverloadRoutes = int(HopHysteresis / RelayLoadPenalty)
)

// LoadPenalty adds progressive pricing only when a volunteer carries more than
// threshold active downstream routes, adapting cleanly to any room size.
// Mild overload stays within HopHysteresis to avoid route flapping; severe
// overload scales progressively above HopHysteresis so saturated hubs shed load.
func LoadPenalty(active, threshold int) float64 {
	if threshold < 2 {
		threshold = 2
	}
	if active <= threshold {
		return 0
	}
	excess := active - threshold
	if excess <= mildOverloadRoutes {
		return float64(excess) * RelayLoadPenalty
	}
	return min(MaxRelayLoadCost, HopHysteresis+float64(excess-mildOverloadRoutes)*0.75)
}

// RelayAffinity breaks near-ties consistently per source and destination.
// Use the MurmurHash3 finalizer on the three room slots. The sub-millisecond
// bias stays local and cannot accumulate across advertised links.
func RelayAffinity(source, destination, via byte) float64 {
	x := uint32(source)<<16 | uint32(destination)<<8 | uint32(via)
	x = (x ^ x>>16) * 0x85ebca6b
	x = (x ^ x>>13) * 0xc2b2ae35
	return float64(x>>24) / 256
}
