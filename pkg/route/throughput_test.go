package route

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// A tick contains one datagram for each other member. Each destination
// owns its pacing history, while the sending session shares a single batch.
func BenchmarkUnicastTick(b *testing.B) {
	for _, n := range []int{2, 12, 25, 50} {
		for _, size := range []int{96, 850, MaxPayload} {
			b.Run(fmt.Sprintf("%d/%d", n, size), func(b *testing.B) {
				pacers := make([]Pacer, n-1)
				plan := Plan{Primary: "udp4", K: 1, Paths: []Sample{{Name: "udp4", Up: true, RTT: 40, Rate: 256000}}}
				now := time.Unix(1, 0)
				buf := make([]byte, size)
				var batch Batch
				slots := func(string) int { return 12 }
				b.SetBytes(int64((n - 1) * size))
				b.ReportAllocs()
				var seq uint64
				for b.Loop() {
					seq++
					now = now.Add(16 * time.Millisecond)
					for i := range pacers {
						if _, err := pacers[i].ScheduleInto(&batch, plan, now, seq, buf, slots); err != nil {
							b.Fatal(err)
						}
					}
				}
			})
		}
	}
}

func TestPacingCatchUp(t *testing.T) {
	now := time.Unix(5, 0)
	data := make([]byte, 1000-FrameOverhead)
	for _, tc := range []struct {
		name            string
		tx, gap, credit time.Duration
	}{
		{"elapsed only", 5, 40, 40},
		{"time bound", 5, 500, 250},
		{"frame bound", 2, 500, 128},
		{"idle", 5, 1000, 0},
		{"slow writer", 300, 500, 0},
		{"existing debt", 5, -50, -50},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := tc.tx * time.Microsecond
			rate := 1000 * float64(time.Second) / float64(tx)
			p := Plan{Primary: "udp4", K: 1, Paths: []Sample{{Name: "udp4", Up: true, Rate: rate}}}
			s := Pacer{window: now, last: now, demand: rate}
			s.paths[0] = reservation{p.Primary, now.Add(-tc.gap * time.Microsecond)}
			// One coarse clock tick. The excess packets must wait, even when
			// no time passes between successive calls to Schedule.
			for i := range 80 {
				got, err := s.Schedule(p, now, uint64(i+1), data)
				want := now.Add(max(0, time.Duration(i)*tx-tc.credit*time.Microsecond))
				if err != nil || !got[0].At.Equal(want) {
					t.Fatalf("frame %d, expected %v, got %v, err %v", i, want, got, err)
				}
			}
		})
	}
}

func TestPacingCatchUpIsolation(t *testing.T) {
	now := time.Unix(5, 0)
	for _, tc := range []struct {
		name   string
		change func(*Pacer, *Plan)
	}{
		{"new flow", func(s *Pacer, _ *Plan) { s.demand = 0 }},
		{"different path", func(s *Pacer, _ *Plan) { s.paths[0].name = "tcp6" }},
		{"lifting cap", func(s *Pacer, _ *Plan) { s.lastCap = 1e6 }},
		{"negotiated cap", func(_ *Pacer, p *Plan) { p.Ceiling = 100e6 }},
		{"rising RTT", func(_ *Pacer, p *Plan) { p.Cautious = true }},
		{"braking", func(_ *Pacer, p *Plan) { p.Brake = true }},
		{"draining", func(_ *Pacer, p *Plan) { p.draining = true }},
	} {
		p := Plan{Primary: "udp4", K: 1, Paths: []Sample{{Name: "udp4", Up: true, Rate: 100e6}}}
		s := Pacer{window: now, last: now, demand: 200e6}
		// Make the first slot the oldest so the new path actually reuses it.
		for i := range s.paths {
			s.paths[i].next = now
		}
		s.paths[0] = reservation{p.Primary, now.Add(-500 * time.Microsecond)}
		tc.change(&s, &p)
		_, err := s.Schedule(p, now, 1, make([]byte, 1000-FrameOverhead))
		if err != nil || s.paths[0].next.Sub(now) != 10*time.Microsecond {
			t.Errorf("%s: expected a full frame interval, got %v, err %v", tc.name, s.paths[0].next.Sub(now), err)
		}
	}
}

// Compare the specialized sender against the full reservation transaction.
// Vary the prior ceiling, writer debt and admission window on every packet.
func TestSinglePacketMatchesDraft(t *testing.T) {
	var single, regular Pacer
	var a, b Batch
	now := time.Unix(7, 0)
	for i := 1; i <= 2048; i++ {
		now = now.Add(time.Duration(i%7) * time.Millisecond)
		name := [...]string{"udp4", "tcp4", "udp6", "tcp6"}[(i/17)%4]
		p := Plan{Primary: name, K: 1, Paths: []Sample{{Name: name, Rate: float64(7000 + i*173%140000)}}}
		data := make([]byte, 1+(i*43)%maxWirePayload)
		if i%3 == 0 {
			p.Paths[0].Rate *= 100
		}
		p.K = (len(data) + defaultShardBytes - 1) / defaultShardBytes
		admit := now.Add(time.Duration(i%33) * time.Millisecond)
		if i%11 == 0 {
			regular.lastCap, single.lastCap = 80000, 80000
			regular.global, single.global = now.Add(time.Second), now.Add(time.Second)
		}
		got, err := single.singleWriter(&a, &p, now, admit, uint64(i), data)
		want, expected := regular.schedule(&b, &p, now, admit, uint64(i), data, [maxPaths]int{p.K})
		if len(want) == 2 && want[1].At.Sub(want[0].At) < time.Millisecond {
			want[1].At = want[0].At
		}
		if (err == nil) != (expected == nil) || single != regular || !reflect.DeepEqual(got, want) {
			t.Fatalf("different packet or reservation at %d (%v / %v)", i, err, expected)
		}
	}
}

func TestSplitDatagramPacing(t *testing.T) {
	now := time.Unix(5, 0)
	data := make([]byte, MaxPayload)
	for _, tc := range []struct {
		rate, ceiling float64
		burst         bool
	}{
		{2e6, 0, true}, {2e6, 2e6, false}, {2e5, 0, false},
	} {
		var pace Pacer
		plan := Plan{Primary: "udp4", K: 1, Paths: []Sample{{Name: "udp4", Rate: tc.rate}}, Ceiling: tc.ceiling}
		first, err := pace.Schedule(plan, now, 1, data)
		if err != nil || len(first) != 2 || first[0].At.Equal(first[1].At) != tc.burst {
			t.Fatal("split pacing", tc, err)
		}
		next, err := pace.Schedule(plan, now, 2, data)
		tx := time.Duration(float64(MaxPayload/2+FrameOverhead) * float64(time.Second) / tc.rate)
		if err != nil || !next[0].At.Equal(now.Add(2*tx)) {
			t.Fatal("serialization debt lost", tc, err)
		}
	}
}
