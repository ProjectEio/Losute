package route

import (
	"fmt"
	"testing"
	"time"
)

// Use the same frame size, aggregate load and established application flows
// at every width. Keep the writer callback on the measured send path.
func BenchmarkParallelWriters(b *testing.B) {
	benchmarkWriters(b, false)
}

// Shrinking the plan leaves expired reservations behind. Keep the ledger
// full so extra work on inactive channels remains visible.
func BenchmarkWritersAfterContraction(b *testing.B) {
	benchmarkWriters(b, true)
}

func benchmarkWriters(b *testing.B, contracted bool) {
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
			if contracted {
				for i := range MaxPaths {
					name := ChannelName(names[i%len(names)], i/len(names)+1)
					s.paths[i] = reservation{name: name, next: now.Add(-time.Second)}
				}
			}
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

func BenchmarkWindowRepairEncode(b *testing.B) {
	var w windowEncoder
	payload := make([]byte, 1200)
	for seq := range winRepairSpan {
		w.record(uint64(seq+1), payload)
	}
	b.ReportAllocs()
	for b.Loop() {
		w.sinceRep = 1
		frame, _ := w.nextRepair(1, 1, MaxPayload)
		if len(frame) != header+2+len(payload) {
			b.Fatal("missing repair")
		}
	}
}

// Plan order changes independently of existing reservations. A cached
// index must never let a writer skip its debt or charge a different path.
func TestWriterReservationFollowsName(t *testing.T) {
	now := time.Unix(300, 0)
	var d draft
	d.pending.paths[0] = reservation{"udp4", now.Add(3 * time.Millisecond)}
	d.pending.paths[1] = reservation{"udp6", now.Add(6 * time.Millisecond)}
	d.plan.Paths = []Sample{{Name: "udp6", Rate: 1e6}, {Name: "udp4", Rate: 1e6}}
	d.now, d.admission, d.size = now, now.Add(MaxQueue), 1200
	for i := range 3 {
		for j, v := range d.plan.Paths {
			c, ok := d.candidate(j, false)
			want := d.pending.slot(v.Name, now)
			if !ok || c.slot != want || !c.start.Equal(d.pending.paths[want].next) {
				t.Fatalf("pass %d path %s slot=%d start=%v want=%d", i, v.Name, c.slot, c.start, want)
			}
		}
		if i == 0 {
			d.plan.Paths[0], d.plan.Paths[1] = d.plan.Paths[1], d.plan.Paths[0]
		} else {
			d.pending.paths[0], d.pending.paths[1] = d.pending.paths[1], d.pending.paths[0]
		}
	}
}
