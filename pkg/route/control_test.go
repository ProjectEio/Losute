package route

import (
	"errors"
	"testing"
	"time"
)

func TestFeedbackReorderAndDuplicates(t *testing.T) {
	var receiver Receiver
	now := time.Unix(20, 0)
	for _, seq := range []uint64{1, 3, 2, 3, 5, 6, 7, 8} {
		receiver.Observe(seq, now.UnixMicro()-50000, 100, now)
	}
	f := receiver.Snapshot(now.Add(time.Second))
	if f.Reordered != 1 || f.Delivery != 700 || f.Loss < .19 || f.Loss > .21 || f.Burst != 1 {
		t.Fatalf("feedback %+v", f)
	}
}

func TestReorderGraceLearnsAndExpires(t *testing.T) {
	var r Receiver
	at := time.Unix(3, 0)
	for i := uint64(1); i <= 64; i++ {
		if i != 53 && i != 57 {
			r.Observe(i, at.UnixMicro(), 300, at)
		}
	}
	r.Observe(53, at.UnixMicro(), 300, at)
	if f := r.Snapshot(at); f.Loss != 0 || f.Burst != 0 || f.Reordered != 1 {
		t.Fatal("pending reorder treated as loss", f)
	}
	// The grace region shrinks on idle reports. The pending hole
	// must be charged once, independently of the already reported prefix.
	losses := 0
	for i := range 7 {
		f := r.Snapshot(at.Add(time.Duration(i+1) * ReportInterval))
		if f.Loss == 0 && f.Burst == 0 {
			continue
		}
		if f.Burst != 1 || f.Loss != 1-float64(5)/6 {
			t.Fatal("unresolved gap", f)
		}
		losses++
	}
	if losses != 1 {
		t.Fatalf("pending hole charged %d times", losses)
	}
	r.Observe(57, at.UnixMicro(), 300, at.Add(time.Second))
	if f := r.Snapshot(at.Add(1500 * time.Millisecond)); f.Loss != 0 || f.Burst != 0 {
		t.Fatal("late repair", f)
	}
}

func TestGrowthRequiresConsecutiveLoad(t *testing.T) {
	var c Controller
	base := Sample{Up: true, Name: "udp6", RTT: 30, MinRTT: 25}
	step := func(rate float64) float64 { return c.Update(base, Report{Delivery: rate}, 0).Rate }
	first := step(InitialRate)
	if first > InitialRate*1.1 {
		t.Fatal("grew on first burst", first)
	}
	second := step(first)
	third := step(second)
	if second != 2*first || third != 2*second {
		t.Fatal("window charged to the wrong pacing rate", first, second, third)
	}
	step(0)
	if next := step(third); next > third*1.1 {
		t.Fatal("idle window authorized growth", next)
	}
}

func TestControllerLoad(t *testing.T) {
	c := Controller{}
	base := Sample{Name: "udp4", RTT: 30, MinRTT: 30, Up: true}
	clean := c.Update(base, Report{Delivery: 60000}, 0)
	if clean.Rate <= InitialRate {
		t.Fatal("rate never increased")
	}
	congested := c.Update(base, Report{Delivery: 22000, Queue: 76, Loss: .09}, 0)
	if congested.Rate >= clean.Rate {
		t.Fatal("no backoff")
	}
	if c.Update(base, Report{Delivery: 22000}, 9000).Rate > 9000 {
		t.Fatal("budget exceeded")
	}
}

func TestPacingAndAdmission(t *testing.T) {
	var s Pacer
	routes := []Sample{{Name: "udp4", Rate: 50000, RTT: 12, Up: true}, {Name: "tcp6", Rate: 50000, RTT: 16, Up: true}}
	selector := Selector{}
	plan := selector.Choose(routes, true, true)
	now := time.Now()
	used := map[string]bool{}
	rejected := false
	for seq := range 12 {
		pkts, err := s.Schedule(plan, now, uint64(seq+1), make([]byte, 600))
		if errors.Is(err, ErrBusy) {
			rejected = true
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, pkt := range pkts {
			if pkt.At.After(now.Add(MaxQueue)) {
				t.Fatal("late admission")
			}
			used[pkt.Path] = true
		}
	}
	if !rejected || len(used) != 2 {
		t.Fatalf("admission: busy=%v paths=%v", rejected, used)
	}
	plan.Ceiling = 10000
	var capped Pacer
	pkts, err := capped.Schedule(plan, now, 1, make([]byte, 1000))
	if err != nil || !pkts[0].At.Equal(now) {
		t.Fatal("first payload delayed")
	}
	if _, err = capped.Schedule(plan, now, 2, make([]byte, 1000)); !errors.Is(err, ErrBusy) {
		t.Fatal("peer cap ignored")
	}
}

func TestIdleBeforeFirstObservation(t *testing.T) {
	var r Receiver
	now := time.Unix(10, 0)
	r.Snapshot(now)
	// The peer wall clock is hours ahead. The first transit time must
	// establish a reference, even after several empty heartbeats.
	r.Observe(1, now.Add(3*time.Hour).UnixMicro(), 100, now.Add(time.Millisecond))
	got := r.Snapshot(now.Add(time.Second))
	if got.Queue != 0 || got.Jitter != 0 || got.Delivery != 100 {
		t.Fatalf("clock offset leaked into feedback: %+v", got)
	}
}

func TestControllerRecoveryAndCap(t *testing.T) {
	c := Controller{}
	base := Sample{Up: true, RTT: 120, Jitter: 16, MinRTT: 30}
	old := c.Update(base, Report{Delivery: 15000, Queue: 95}, 0)
	if old.Rate >= InitialRate {
		t.Fatal("old bottleneck not learned")
	}
	fresh := Sample{Up: true, RTT: 29, Jitter: 2, MinRTT: 29}
	v := c.Update(fresh, Report{Delivery: 1000, Queue: 170}, 4000)
	if v.Rate != 4000 || v.Queue != 0 {
		t.Fatalf("stale feedback after route change: %+v", v)
	}
	if c.Update(fresh, Report{}, 0).Rate != InitialRate {
		t.Fatal("removing a cap left the estimator throttled")
	}
}

func TestPacerBurstAndIdle(t *testing.T) {
	var p Pacer
	now := time.Unix(50, 0)
	for i := range 10 {
		p.observe(now.Add(time.Duration(i)*time.Microsecond), 400)
	}
	p.observe(now.Add(100*time.Millisecond), 400)
	if p.demand != 40000 {
		t.Fatal(p.demand)
	}
	p.observe(now.Add(time.Second), 400)
	if p.demand != 0 {
		t.Fatal("old demand after idle")
	}
}

func TestPacerWriterCapacity(t *testing.T) {
	var p Pacer
	plan := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4"}, {Name: "tcp6"}}, K: 2, M: 1, Ceiling: 12000}
	now := time.Unix(1, 0)
	freeSlots := func(string) int { return 0 }
	if _, err := p.ScheduleInto(nil, plan, now, 1, make([]byte, 320), freeSlots); !errors.Is(err, ErrBusy) {
		t.Fatalf("full writers: %v", err)
	}
	freeSlots = func(name string) int {
		if name == "tcp6" {
			return 1
		}
		return 0
	}
	pkts, err := p.ScheduleInto(nil, plan, now, 2, make([]byte, 320), freeSlots)
	if err != nil || len(pkts) != 1 || pkts[0].Path != "tcp6" || pkts[0].Frame[10] != 1 || !pkts[0].At.Equal(now) {
		t.Fatalf("fallback failed: %v %v", pkts, err)
	}
	// A higher budget shortens serialization debt without granting a burst.
	plan.Ceiling = 24000
	pkts, err = p.ScheduleInto(nil, plan, now, 3, make([]byte, 320), freeSlots)
	if err != nil || len(pkts) != 1 || pkts[0].At.Sub(now) < 16*time.Millisecond {
		t.Fatal("lost pacing debt on cap raise")
	}
}

func TestIndependentRepairs(t *testing.T) {
	var p Pacer
	plan := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4"}, {Name: "udp6"}, {Name: "tcp6"}}, K: 1, M: 1, Duplicate: true}
	pkts, err := p.Schedule(plan, time.Unix(1, 0), 1, []byte("hello"))
	if err != nil || len(pkts) != 3 || pkts[0].Path == pkts[1].Path || pkts[0].Path == pkts[2].Path || pkts[1].Path == pkts[2].Path {
		t.Fatalf("shared repair destination: %v %v", pkts, err)
	}
}

func TestLearnedServiceRate(t *testing.T) {
	var c Controller
	base := Sample{Name: "udp4", Up: true, RTT: 40, MinRTT: 40}
	step := func(rate, queue float64) float64 { return c.Update(base, Report{Delivery: rate, Queue: queue}, 0).Rate }
	const limit = 50000
	rate := step(limit, 35)
	for range 16 {
		rate = step(min(limit, rate), 0)
		if rate > 1.25*limit {
			t.Fatal("rate doubled after draining the queue", rate)
		}
	}
	// One compressed window cannot remove the learned constraint.
	if rate = step(2*limit, 0); rate > 1.3*limit {
		t.Fatal("single burst authorized a ramp", rate)
	}
	step(limit, 0)
	for range 16 {
		rate = step(rate, 0)
	}
	if rate < 4*limit {
		t.Fatal("stale bottleneck after a capacity increase", rate)
	}
}
