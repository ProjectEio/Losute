package route

import (
	"cmp"
	"math"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestResumeOnSlowerPath(t *testing.T) {
	var r Receiver
	now := time.Unix(200, 0)
	r.Observe(1, now.UnixMicro()-10000, 600, now)
	r.Snapshot(now.Add(150 * time.Millisecond))
	// A quiet writer resumes on a route with 300 ms of extra propagation
	// delay. Its sequence number need not have a gap after an outage.
	now = now.Add(4 * time.Second)
	for i := range 24 {
		at := now.Add(time.Duration(i) * 5 * time.Millisecond)
		r.Observe(uint64(i+2), at.UnixMicro()-310000, 600, at)
	}
	report := r.Snapshot(now.Add(150 * time.Millisecond))
	if report.Queue != 0 || report.Jitter != 0 || report.Loss != 0 {
		t.Fatalf("propagation delay counted as queue pressure after idle: %+v", report)
	}
	// A long receive gap alone is insufficient. A packet sent just after
	// the previous one can still be held by the network or a TCP retry.
	r.Observe(26, now.Add(120*time.Millisecond).UnixMicro()-310000, 600, now.Add(3*time.Second))
	if q := r.Snapshot(now.Add(4 * time.Second)).Queue; q <= 0 {
		t.Fatal("ignored a packet delayed in flight")
	}
}

func TestChangingPathRanking(t *testing.T) {
	var s Selector
	rng := rand.New(rand.NewPCG(32, 7))
	names := []string{"udp4", "udp6", "tcp4", "tcp6"}
	var current string
	for round := range 2000 {
		var input, want []Sample
		floor := math.Inf(1)
		for _, name := range names {
			v := Sample{Name: name, Up: rng.IntN(4) != 0, Stalled: rng.IntN(12) == 0,
				RTT: float64(rng.IntN(200)), Jitter: float64(rng.IntN(40)), Queue: float64(rng.IntN(45)), Loss: rng.Float64() / 2}
			input = append(input, v)
			if !v.Up || v.Stalled {
				continue
			}
			want = append(want, v)
			if v.Loss < .35 && v.Queue < 24 {
				floor = min(floor, v.Jitter)
			}
		}
		floor = max(18, 1.5*floor)
		slices.SortStableFunc(want, func(a, b Sample) int { return cmp.Compare(a.cost(floor), b.cost(floor)) })
		for i, v := range want {
			best := want[0].cost(floor)
			if v.Name == current && v.cost(floor) <= best+max(10, best*.17) {
				copy(want[1:i+1], want[:i])
				want[0] = v
				break
			}
		}
		if got := s.rank(input); !slices.Equal(got, want) {
			t.Fatalf("ranking changed at round %d: got %+v want %+v", round, got, want)
		}
		current = s.Choose(input, true, true).Primary
	}
}

func TestBurstLengthAcrossPartialWindows(t *testing.T) {
	rng := rand.New(rand.NewPCG(99, 63))
	for n := 1; n <= 64; n++ {
		for trial := range 64 {
			var mask uint64
			if trial != 0 {
				mask = rng.Uint64() & ((1 << n) - 1)
			}
			var r Receiver
			r.window.highest = uint64(n)
			for j := range n {
				if mask&(1<<j) != 0 {
					idx := uint64(n - j)
					r.window.seen[idx/64] |= 1 << (idx % 64)
				}
			}
			want, run := 0, 0
			for i := 3; i < n; i++ {
				if mask&(1<<i) == 0 {
					run++
					want = max(want, run)
				} else {
					run = 0
				}
			}
			if got := r.Snapshot(time.Unix(100, 0)).Burst; got != want {
				t.Fatalf("window %d mask %x: got %d want %d", n, mask, got, want)
			}
		}
	}
}

func BenchmarkChangingSelector(b *testing.B) {
	var s Selector
	paths := []Sample{
		{Name: "udp4", Up: true, RTT: 50, MinRTT: 30},
		{Name: "tcp4", Up: true, RTT: 47, Jitter: 13},
		{Name: "udp6", Up: true, RTT: 41, Jitter: 21},
		{Name: "tcp6", Up: true, RTT: 73, Jitter: 10},
	}
	b.ReportAllocs()
	var i uint64
	for b.Loop() {
		i++
		paths[0].Jitter = float64(i % 32)
		paths[2].Queue = float64((i * 7) % 31)
		paths[3].Up = i%8 != 0
		s.Choose(paths, true, true)
	}
}

func BenchmarkReceiverLossFeedback(b *testing.B) {
	var r Receiver
	now := time.Unix(1, 0)
	for i := uint64(1); i <= 64; i++ {
		if i%11 < 8 {
			r.Observe(i, now.UnixMicro(), 600, now)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		r.Snapshot(now)
	}
}
