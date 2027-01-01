package stunpool

import (
	"cmp"
	"slices"
	"time"
)

// Peer sessions share a pool. Reuse its order until a measurement changes
// or the earliest retry becomes due. The pool lock owns all three slices.
type ranking struct {
	ready, fresh, delayed []int
	valid                 bool
}

func (r *ranking) refresh(now time.Time, count int, at func(int) *health) {
	if r.valid && (len(r.delayed) == 0 || now.Before(at(r.delayed[0]).backoffUntil)) {
		return
	}
	r.ready, r.fresh, r.delayed = r.ready[:0], r.fresh[:0], r.delayed[:0]
	for i := range count {
		h := at(i)
		switch {
		case now.Before(h.backoffUntil):
			r.delayed = append(r.delayed, i)
		case h.ok:
			r.ready = append(r.ready, i)
		default:
			r.fresh = append(r.fresh, i)
		}
	}
	slices.SortStableFunc(r.ready, func(i, j int) int {
		return cmp.Compare(at(i).expected(), at(j).expected())
	})
	slices.SortStableFunc(r.delayed, func(i, j int) int {
		a, b := at(i), at(j)
		return cmp.Or(a.backoffUntil.Compare(b.backoffUntil), cmp.Compare(a.failures, b.failures), cmp.Compare(a.expected(), b.expected()))
	})
	r.valid = true
}

// Rotate unmeasured servers only. Split at the cursor without copying or
// changing the shared order for concurrent joins.
func (r *ranking) rotated(cursor int) ([]int, []int) {
	if len(r.fresh) < 2 {
		return r.fresh, nil
	}
	k := cursor % len(r.fresh)
	return r.fresh[k:], r.fresh[:k]
}
