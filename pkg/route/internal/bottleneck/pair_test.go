package bottleneck

import (
	"testing"
	"time"
)

func TestPairLifecycle(t *testing.T) {
	var a, b, quiet Series
	var p Pair
	now := time.Unix(10, 0)
	for i := range window {
		now = now.Add(time.Millisecond)
		delay := 8 + float64(i%3)*4
		if !a.Observe(now, delay, time.Millisecond) || a.Observe(now, 99, time.Millisecond) {
			t.Fatal("sample spacing")
		}
		b.Observe(now, delay*2, time.Millisecond)
	}
	p.Observe(now, &a, &b)
	if p.Coupled() {
		t.Fatal("coupled after a single observation")
	}
	p.Observe(now, &b, &a)
	if !p.Coupled() {
		t.Fatal("correlated paths remained separate")
	}
	quiet.Observe(now, 0, time.Millisecond)
	for i := range releaseReports {
		p.Observe(now, &a, &quiet)
		if p.Coupled() != (i+1 < releaseReports) {
			t.Fatalf("miss %d", i+1)
		}
	}
	p.Observe(now, &a, &b)
	p.Observe(now, &a, &b)
	now = now.Add(staleAfter + time.Nanosecond)
	a.Observe(now, 12, time.Millisecond)
	p.Observe(now, &a, &b)
	if p.Coupled() {
		t.Fatal("stale pair survived")
	}
}
