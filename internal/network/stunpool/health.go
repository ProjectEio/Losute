package stunpool

import (
	"cmp"
	"net/netip"
	"slices"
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

type ranking struct {
	ready, fresh, delayed []int
}

func (r *ranking) add(i int, h health, now time.Time) {
	switch {
	case now.Before(h.backoffUntil):
		r.delayed = append(r.delayed, i)
	case h.ok:
		r.ready = append(r.ready, i)
	default:
		r.fresh = append(r.fresh, i)
	}
}

// Rotate only unmeasured servers. Keep a responding server ahead of a
// slower one, and preserve a deterministic last resort during outages.
func (r *ranking) order(rotation int, at func(int) health) {
	slices.SortStableFunc(r.ready, func(i, j int) int { return cmp.Compare(at(i).expected(), at(j).expected()) })
	slices.SortStableFunc(r.delayed, func(i, j int) int {
		a, b := at(i), at(j)
		return cmp.Or(a.backoffUntil.Compare(b.backoffUntil), cmp.Compare(a.failures, b.failures), cmp.Compare(a.expected(), b.expected()))
	})
	if n := len(r.fresh); n > 1 {
		k := rotation % n
		r.fresh = append(r.fresh[k:n:n], r.fresh[:k]...)
	}
}
