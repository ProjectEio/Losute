package bottleneck

import "time"

// Series accepts at most one delay sample per measurement interval.
// An unset timestamp permits callers without a sampling clock.
type Series struct {
	last   time.Time
	signal Signal
}

func (s *Series) Last() time.Time { return s.last }

func (s *Series) Observe(now time.Time, queueMS float64, spacing time.Duration) bool {
	if !now.IsZero() && !s.last.IsZero() && now.Sub(s.last) < spacing {
		return false
	}
	s.signal.Observe(queueMS)
	s.last = now
	return true
}

// Pair enters after two matching observations and leaves after three
// consecutive misses. Stale measurements invalidate the decision immediately.
type Pair struct {
	hits, misses uint8
	coupled      bool
}

const (
	staleAfter     = 2 * time.Second
	confirmReports = 2
	releaseReports = 3
)

func (p *Pair) Coupled() bool { return p.coupled }

func (p *Pair) Observe(now time.Time, a, b *Series) {
	if !now.IsZero() && (now.Sub(a.last) > staleAfter || now.Sub(b.last) > staleAfter) {
		*p = Pair{}
		return
	}
	if Correlated(&a.signal, &b.signal) {
		p.misses = 0
		p.hits = min(confirmReports, p.hits+1)
		if p.hits >= confirmReports {
			p.coupled = true
		}
		return
	}
	if p.hits > 0 {
		p.hits--
	}
	p.misses++
	if p.misses >= releaseReports {
		*p = Pair{}
	}
}
