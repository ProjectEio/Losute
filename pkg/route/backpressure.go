package route

import (
	"math"
	"time"
)

const (
	rateCapMin   = 16000.0     // 128 Kbps (b=1)
	rateCapMax   = 256000000.0 // ~2.05 Gbps (b=255)
	rateCapSteps = 254.0
	bpWindow     = 600 * time.Millisecond
)

var rateCapRatio = math.Pow(rateCapMax/rateCapMin, 1.0/rateCapSteps)
var rateCapLogRatio = math.Log(rateCapRatio)

// EncodeRateCap quantizes a byte/s rate ceiling into a single wire byte.
// Zero means unlimited; 1..255 span 16 KB/s..256 MB/s with ~3.9% log steps.
func EncodeRateCap(bps float64) byte {
	if bps <= 0 {
		return 0
	}
	if bps <= rateCapMin {
		return 1
	}
	if bps >= rateCapMax {
		return 255
	}
	step := int(math.Round(math.Log(bps/rateCapMin)/rateCapLogRatio)) + 1
	return byte(min(255, max(1, step)))
}

// DecodeRateCap restores a quantized 1-byte rate ceiling in bytes/s.
func DecodeRateCap(b byte) float64 {
	if b == 0 {
		return 0
	}
	return rateCapMin * math.Pow(rateCapRatio, float64(b-1))
}

// RelayBackpressure computes fair-share multi-hop bottleneck ceilings to
// beacon back to upstream senders whenever a forwarded downstream leg drops
// packets, builds queue (>8ms), or propagates an even tighter downstream cap.
type RelayBackpressure struct {
	active        map[uint16]time.Time // key = (fromSlot<<8)|nextSlot
	congestedAt   [LastSlot + 1]time.Time
	hopRate       [LastSlot + 1]float64
	downstreamCap [LastSlot + 1]float64
	downstreamAt  [LastSlot + 1]time.Time
}

// ObserveDownstreamCap records a 1-byte bottleneck cap advertised by nextSlot
// so multi-hop cascades (e.g. A->R1->R2->B) propagate the tightest cap upstream.
func (rb *RelayBackpressure) ObserveDownstreamCap(nextSlot byte, capBps float64, now time.Time) {
	if capBps <= 0 {
		return
	}
	rb.downstreamCap[nextSlot] = capBps
	rb.downstreamAt[nextSlot] = now
	rb.congestedAt[nextSlot] = now
}

// ObserveForward records one forwarded packet from fromSlot toward nextSlot.
func (rb *RelayBackpressure) ObserveForward(fromSlot, nextSlot byte, dropped bool, nextRate, nextQueue float64, now time.Time) {
	if rb.active == nil {
		rb.active = make(map[uint16]time.Time, 16)
	}
	rb.active[uint16(fromSlot)<<8|uint16(nextSlot)] = now
	if nextRate > 0 {
		rb.hopRate[nextSlot] = nextRate
	}
	hasDownstream := rb.downstreamCap[nextSlot] > 0 && now.Sub(rb.downstreamAt[nextSlot]) < bpWindow
	if dropped || nextQueue > 8 || hasDownstream {
		rb.congestedAt[nextSlot] = now
	}
}

// CapFor returns the fair-share byte/s ceiling to advertise back to upstreamSlot
// (0 if none of upstreamSlot's active forwarded destinations are congested).
func (rb *RelayBackpressure) CapFor(upstreamSlot byte, now time.Time) float64 {
	if len(rb.active) == 0 {
		return 0
	}
	// Prune stale sender->next edges and count active senders per destination.
	var sendersPerNext [LastSlot + 1]int
	var upstreamTargets [LastSlot + 1]bool
	anyTarget := false
	for key, ts := range rb.active {
		if now.Sub(ts) >= bpWindow {
			delete(rb.active, key)
			continue
		}
		from := byte(key >> 8)
		next := byte(key)
		sendersPerNext[next]++
		if from == upstreamSlot {
			upstreamTargets[next] = true
			anyTarget = true
		}
	}
	if !anyTarget {
		return 0
	}

	bestCap := 0.0
	for next := range LastSlot + 1 {
		if !upstreamTargets[next] || now.Sub(rb.congestedAt[next]) >= bpWindow {
			continue
		}
		effCap := rb.hopRate[next]
		if rb.downstreamCap[next] > 0 && now.Sub(rb.downstreamAt[next]) < bpWindow {
			if effCap <= 0 || rb.downstreamCap[next] < effCap {
				effCap = rb.downstreamCap[next]
			}
		}
		if effCap <= 0 {
			continue
		}
		n := max(1, sendersPerNext[next])
		// Fair-share cap per active upstream sender with +3% headroom so
		// downstream can still probe slightly upward once congestion eases.
		fair := (effCap / float64(n)) * 1.03
		if bestCap == 0 || fair < bestCap {
			bestCap = fair
		}
	}
	return bestCap
}
