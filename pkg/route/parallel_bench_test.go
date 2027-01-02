package route

import (
	"fmt"
	"testing"
	"time"
)

// Use the same frame size, aggregate load and established application flows
// at every width. Keep the writer callback on the measured send path.
func BenchmarkParallelWriters(b *testing.B) {
	for _, width := range []int{1, 2, 4, 8, 16, MaxPaths} {
		b.Run(fmt.Sprint(width), func(b *testing.B) {
			var s Pacer
			var batch Batch
			var paths []Sample
			for i := range width {
				name := ChannelName(names[i%len(names)], i/len(names)+1)
				paths = append(paths, Sample{Name: name, Up: true, Rate: 8e6 / float64(width), RTT: 24, MinRTT: 24, Jitter: 1})
			}
			var selector Selector
			plan := selector.Choose(paths, true, true)
			free := func(string) int { return 64 }
			now := time.Unix(300, 0)
			buf := make([]byte, 1200)
			var seq uint64
			b.SetBytes(int64(len(buf)))
			b.ReportAllocs()
			for b.Loop() {
				plan.Flow = uint32(seq%32) + 1
				seq++
				now = now.Add(320 * time.Microsecond)
				if _, err := s.ScheduleInto(&batch, plan, now, seq, buf, free); err != nil {
					b.Fatalf("%v seq=%d demand=%f admitted=%f lastCap=%f global=%v path0=%v", err, seq, s.demand, s.admitted, s.lastCap, s.global.Sub(now), s.paths[0].next.Sub(now))
				}
			}
		})
	}
}

func BenchmarkChannelFeedback(b *testing.B) {
	for _, width := range []int{4, 8, 16, MaxPaths} {
		b.Run(fmt.Sprint(width), func(b *testing.B) {
			var s SharedBottleneck
			var p Plan
			for i := range width {
				name := ChannelName(names[i%len(names)], i/len(names)+1)
				s.slot(name)
				p.Paths = append(p.Paths, Sample{Name: name, Up: true, Rate: 1e6, Delivery: 900000, Queue: 10})
				if i > 0 && i%2 == 1 {
					a, other := &s.tracks[i-1].signal, &s.tracks[i].signal
					for k := range 10 {
						delay := float64(10 + k%3*5)
						a.Observe(time.Time{}, delay, 0)
						other.Observe(time.Time{}, delay, 0)
						s.pair(i-1, i).Observe(time.Time{}, a, other)
					}
					if !s.coupled(i-1, i) {
						b.Fatal("missing pair")
					}
				}
			}
			b.ReportAllocs()
			for b.Loop() {
				s.Apply(&p)
			}
		})
	}
}
