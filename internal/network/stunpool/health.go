package stunpool

import (
	"net/netip"
	"time"
)

// Health belongs to one server in one protocol and address family. Reset
// it on route changes. A cancelled round is never recorded as a failure.
type health struct {
	ip             netip.Addr
	rtt, deviation time.Duration
	ok             bool
	failures       int
	backoffUntil   time.Time
}

func (h *health) record(now time.Time, elapsed time.Duration, ok bool) {
	h.ok = ok
	if !ok {
		h.failures++
		delay := stunBaseBackoff
		for n := 1; n < h.failures && delay < stunMaxBackoff; n++ {
			delay *= 2
		}
		h.backoffUntil = now.Add(min(delay, stunMaxBackoff))
		return
	}
	h.failures = 0
	h.backoffUntil = time.Time{}
	if elapsed <= 0 {
		return
	}
	if h.rtt == 0 {
		h.rtt = elapsed
		h.deviation = elapsed / 2
		return
	}
	difference := (elapsed - h.rtt).Abs()
	h.deviation = (3*h.deviation + difference) / 4
	h.rtt = (7*h.rtt + elapsed) / 8
}

// Use the smoothed RTT plus its measured variation. A service with no
// timing information must never win by appearing to take zero time.
func (h health) expected() time.Duration {
	if h.rtt == 0 {
		return time.Duration(1<<63 - 1)
	}
	return h.rtt + h.deviation
}
