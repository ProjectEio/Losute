package route

import (
	"bytes"
	"errors"
	"testing"
	"time"
)

func TestReorderRecoverAndDeduplicate(t *testing.T) {
	p := Plan{Paths: []Sample{{Name: "udp4"}, {Name: "udp6"}}, Primary: "udp4", Secondary: "udp6", K: 4, M: 2}
	data := bytes.Repeat([]byte("abc"), 313)
	var frames [][]byte
	seen := map[string]bool{}
	var pacer Pacer
	framesOut, err := pacer.Schedule(p, time.Now(), 1, data)
	for _, packet := range framesOut {
		seen[packet.Path] = true
		frames = append(frames, packet.Frame)
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 {
		t.Fatal("missing path")
	}
	var d Decoder
	delivered := 0
	for _, i := range []int{5, 5, 4, 2, 0, 0, 3, 1, 4} {
		if got, n := d.Push(frames[i]); got != nil {
			if !bytes.Equal(got, data) || n != 2 {
				t.Fatal("reconstruction")
			}
			delivered++
		}
	}
	if delivered != 1 {
		t.Fatal(delivered)
	}
}
func TestSelector(t *testing.T) {
	var s Selector
	a := []Sample{{Name: "udp4", RTT: 10, Up: true}, {Name: "udp6", RTT: 12, Up: true}}
	if s.Choose(a, true, true).Primary != "udp4" {
		t.Fatal("first selection")
	}
	a[0].RTT = 13
	if s.Choose(a, true, true).Primary != "udp4" {
		t.Fatal("flapping")
	}
	a[0].Up = false
	if s.Choose(a, true, true).Primary != "udp6" {
		t.Fatal("failed failover")
	}
	a[1].Up = false
	if s.Choose(a, true, true).Primary != "" {
		t.Fatal("invented a route")
	}
}

func BenchmarkScheduleAndDecode(b *testing.B) {
	for _, tc := range []struct {
		name string
		k, m int
	}{{"plain", 1, 0}, {"race", 1, 1}, {"fec", 2, 1}} {
		b.Run(tc.name, func(b *testing.B) {
			now := time.Unix(1, 0)
			var s Pacer
			var batch Batch
			var d Decoder
			p := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4", Rate: 64000}, {Name: "udp6", Rate: 64000}}, K: tc.k, M: tc.m}
			payload := make([]byte, 320)
			b.ReportAllocs()
			for i := range b.N {
				now = now.Add(40 * time.Millisecond)
				packets, err := s.ScheduleInto(&batch, p, now, uint64(i+1), payload, nil)
				if err != nil || len(packets) != tc.k+tc.m {
					b.Fatal(err)
				}
				for j := len(packets) - 1; j >= 0; j-- {
					d.Push(packets[j].Frame)
				}
			}
		})
	}
}

func BenchmarkRejectedDatagram(b *testing.B) {
	p := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4"}}, K: 2, M: 1}
	freeSlots := func(string) int { return 0 }
	now := time.Unix(1, 0)
	var pacer Pacer
	data := bytes.Repeat([]byte{123}, 320)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := pacer.ScheduleInto(nil, p, now, 1, data, freeSlots); !errors.Is(err, ErrBusy) {
			b.Fatal(err)
		}
	}
}

func testFrames(t *testing.T, p Plan, seq uint64, data []byte) [][]byte {
	t.Helper()
	packets := make([]Packet, p.K+p.M)
	if err := p.encode(seq, data, packets); err != nil {
		t.Fatal(err)
	}
	frames := make([][]byte, len(packets))
	for i, pkt := range packets {
		if cap(pkt.Frame) != len(pkt.Frame) {
			t.Fatal("shard capacity overlaps next frame")
		}
		frames[i] = pkt.Frame
	}
	return frames
}

func TestFrameLayouts(t *testing.T) {
	for k := 1; k <= maxShards; k++ {
		for m := 0; m <= maxShards; m++ {
			for _, n := range []int{1, 17, 319, min(MaxPayload, k*defaultShardBytes)} {
				data := make([]byte, n)
				for i := range data {
					data[i] = byte(i + 1)
				}
				p := Plan{Primary: "udp6", K: k, M: m}
				frames := testFrames(t, p, 1, data)
				for count := k; count < k+m; count++ {
					partial := make([]Packet, count)
					if err := p.encode(1, data, partial); err != nil {
						t.Fatal(err)
					}
					for i, pkt := range partial {
						if !bytes.Equal(pkt.Frame, frames[i]) {
							t.Fatalf("changed partial code %d+%d count=%d shard=%d", k, m, count, i)
						}
					}
				}
				var d Decoder
				for i := len(frames) - 1; i >= 0; i-- {
					got, repairs := d.Push(frames[i])
					if i != m {
						if got != nil {
							t.Fatal("duplicate or incomplete delivery")
						}
					} else if !bytes.Equal(got, data) || repairs != min(k, m) {
						t.Fatalf("%d+%d length %d repair count %d", k, m, n, repairs)
					}
				}
			}
		}
	}
}

func TestRejectUnsupportedLayout(t *testing.T) {
	for _, km := range [][2]int{{0, 0}, {7, 1}, {2, 7}, {1, -1}} {
		p := Plan{Primary: "udp6", Paths: []Sample{{Name: "udp6"}}, K: km[0], M: km[1]}
		var pacer Pacer
		if _, err := pacer.Schedule(p, time.Now(), 1, []byte("x")); !errors.Is(err, ErrFrame) {
			t.Fatal(km, err)
		}
	}
}

func BenchmarkSelectorFeedback(b *testing.B) {
	var s Selector
	paths := []Sample{{Name: "udp4", RTT: 25, Up: true}, {Name: "tcp4", RTT: 20, Up: true}, {Name: "udp6", RTT: 35, Up: true}, {Name: "tcp6", RTT: 60, Up: true}}
	b.ReportAllocs()
	for b.Loop() {
		s.Choose(paths, true, true)
	}
}

func TestReservationReadsEachWriterOnce(t *testing.T) {
	calls := 0
	p := Plan{Primary: "udp4", K: 3, M: 2, Paths: []Sample{{Name: "udp4"}, {Name: "udp6"}}}
	freeSlots := func(name string) int {
		calls++
		if name == "udp4" {
			return 1
		}
		return 0
	}
	var pace Pacer
	packets, err := pace.ScheduleInto(nil, p, time.Now(), 1, []byte("test"), freeSlots)
	if err != nil || len(packets) != 1 || calls != 2 {
		t.Fatal("writer admission", len(packets), err, calls)
	}
	if packets[0].Frame[10] != 1 || packets[0].Frame[11] != 0 {
		t.Fatal("incomplete code")
	}
}

func TestFullMTUAndPacingDebt(t *testing.T) {
	now := time.Unix(100, 0)
	for _, rate := range []float64{2000, 8000, 64000, 1e6} {
		for _, n := range []int{defaultShardBytes, defaultShardBytes + 1, 1200, MaxPayload, maxWirePayload} {
			p := Plan{Primary: "udp6", Paths: []Sample{{Name: "udp6", Rate: rate}}, Ceiling: rate, K: 1}
			var pacer Pacer
			src := bytes.Repeat([]byte{0x3a}, n)
			batch, err := pacer.Schedule(p, now, 1, src)
			want := (n + defaultShardBytes - 1) / defaultShardBytes
			if err != nil || len(batch) != want {
				t.Fatal("MTU not admitted", rate, n, err)
			}
			var d Decoder
			for j := len(batch) - 1; j >= 0; j-- {
				packet := batch[j]
				if len(packet.Frame) > defaultShardBytes+header || packet.At.After(packet.Deadline) {
					t.Fatal("oversize fragment or late admission")
				}
				got, _ := d.Push(packet.Frame)
				if j == 0 && !bytes.Equal(got, src) || j > 0 && len(got) > 0 {
					t.Fatal("bad reassembly")
				}
			}
			debt := float64(n+want*FrameOverhead) / rate
			if pacer.global.Sub(now).Seconds()+1e-8 < debt {
				t.Fatal("pacing debt lost", rate, n)
			}
			if rate <= 8000 {
				if _, err := pacer.Schedule(p, now, 2, []byte{1}); !errors.Is(err, ErrBusy) {
					t.Fatal("low rate burst repeated")
				}
			}
		}
	}
}

func TestShardAdmissionIsAtomic(t *testing.T) {
	p := Plan{Primary: "udp6", Paths: []Sample{{Name: "udp6"}}, K: 1}
	freeSlots := func(string) int { return 1 }
	var pacer Pacer
	now := time.Unix(1, 0)
	if _, err := pacer.ScheduleInto(nil, p, now, 1, make([]byte, MaxPayload), freeSlots); !errors.Is(err, ErrBusy) {
		t.Fatal("half a datagram reserved")
	}
	batch, err := pacer.ScheduleInto(nil, p, now, 2, []byte{42}, freeSlots)
	if err != nil || !batch[0].At.Equal(now) {
		t.Fatal("failed admission left a reservation")
	}
}

func TestBatchKeepsQueuedFramesIndependent(t *testing.T) {
	plan := Plan{Primary: "udp4", K: maxShards, M: maxShards, Duplicate: true,
		Paths: []Sample{{Name: "udp4", Rate: 1e9}, {Name: "udp6", Rate: 1e9}}}
	now := time.Unix(1, 0)
	var work Batch
	var pacer Pacer
	data := bytes.Repeat([]byte{41}, maxWirePayload)
	first, err := pacer.ScheduleInto(&work, plan, now, 1, data, nil)
	if err != nil || len(first) != len(work) {
		t.Fatal("missing packet descriptors", len(first), err)
	}
	queued := append([]Packet(nil), first...)
	clear(data)
	if _, err := pacer.ScheduleInto(&work, plan, now.Add(time.Second), 2, data, nil); err != nil {
		t.Fatal(err)
	}
	var decoder Decoder
	for i := range maxShards {
		got, _ := decoder.Push(queued[i].Frame)
		if i == maxShards-1 && !bytes.Equal(got, bytes.Repeat([]byte{41}, maxWirePayload)) {
			t.Fatal("reused descriptor changed queued frame")
		}
	}
}
