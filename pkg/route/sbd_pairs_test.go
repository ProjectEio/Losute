package route

import (
	"testing"
	"time"

	"losute/pkg/route/internal/bottleneck"
)

func TestBottleneckPairStorage(t *testing.T) {
	var s SharedBottleneck
	seen := make(map[*bottleneck.Pair]bool)
	for i := range maxPaths {
		for j := range i {
			p := s.pair(i, j)
			if p != s.pair(j, i) || seen[p] {
				t.Fatalf("pair collision at %d,%d", i, j)
			}
			seen[p] = true
		}
	}
	if len(seen) != len(s.pairs) {
		t.Fatal("unused pair storage")
	}
}

func TestBottleneckReplacementForgetsPairs(t *testing.T) {
	var s SharedBottleneck
	samples := make([]Sample, maxPaths)
	for i := range samples {
		samples[i] = Sample{Name: ChannelName(names[i%len(names)], i/len(names)+1), Up: true}
	}
	now := time.Unix(10, 0)
	for k := range 10 {
		for i := range samples {
			samples[i].Queue = 10 + float64(k%3)*5
		}
		s.Observe(now, samples)
		now = now.Add(MinReportInterval)
	}
	if !s.Coupled(samples[0].Name, samples[1].Name) {
		t.Fatal("test paths never coupled")
	}
	s.Observe(now, []Sample{{Name: "replacement", Up: true}})
	if s.Coupled("replacement", samples[1].Name) || !s.Coupled(samples[1].Name, samples[2].Name) {
		t.Fatal("slot eviction changed unrelated pairs or leaked old evidence")
	}
}
