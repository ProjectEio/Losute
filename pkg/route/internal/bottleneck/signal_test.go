package bottleneck

import "testing"

func TestCorrelation(t *testing.T) {
	var a, b, flat, opposite Signal
	for i := range 4 * window {
		q := float64(i%5) * 3
		a.Observe(8 + q)
		b.Observe(5 + 2*q)
		opposite.Observe(30 - q)
		flat.Observe(10)
		if got := Correlated(&a, &b); got != (i >= minSamples) {
			t.Fatalf("sample %d: correlation %t", i, got)
		}
		if Correlated(&a, &flat) || Correlated(&a, &opposite) {
			t.Fatal("unrelated queues were coupled")
		}
	}
	for range window {
		b.Observe(0)
	}
	if Correlated(&a, &b) {
		t.Fatal("expired observations were retained")
	}
}
