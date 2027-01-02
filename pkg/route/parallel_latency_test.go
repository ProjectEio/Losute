package route

import (
	"testing"
	"time"
)

func TestParallelBudget(t *testing.T) {
	a := Sample{Up: true, MinRTT: 20, RTT: 38, Queue: 18, Delivery: 1e6, Rate: 2e6, Name: "udp4"}
	b := a
	b.Name = "udp4#2"
	b.Delivery = 2e6
	c := a
	c.Name = "tcp4"
	c.Queue = 0
	v := measureParallel([]Sample{a, b, c})
	want := 4e6 / (1 + 18.0*3/4/float64(ReportInterval/time.Millisecond))
	if !v.backlogged || v.drain != want {
		t.Fatal("incorrect queue debt", v, want)
	}
	c.Delivery = 3e6
	if measureParallel([]Sample{a, b, c}).drain != 0 || measureParallel([]Sample{b, c}).drain != 0 {
		t.Fatal("restricted an independent writer")
	}
	c.MinRTT = 100
	if measureParallel([]Sample{a, b, c}).backlogged {
		t.Fatal("coupled paths with different propagation times")
	}
}

func TestParallelTCPBacklog(t *testing.T) {
	c := Controller{meter: sendMeter{period: ReportInterval, rate: 2e6}}
	v := Sample{Name: "tcp4", MinRTT: 20, RTT: 50}
	f := Report{Delivery: 1e6, Queue: 80, Jitter: 2}
	if got := c.streamBacklog(v, f); got != 78 {
		t.Fatal("ignored growing TCP queue", got)
	}
	v.RTT = 21
	if c.streamBacklog(v, f) != 0 {
		t.Fatal("bunched reads alone caused a drain")
	}
	v.RTT = 50
	f.Delivery = c.meter.rate
	if c.streamBacklog(v, f) != 0 {
		t.Fatal("no service deficit")
	}
}

func TestPriorityDoesNotOvertakeItsOwnFlow(t *testing.T) {
	var s Pacer
	now := time.Unix(10, 0)
	plan := Plan{Primary: "udp4", K: 1, Flow: 1, Paths: []Sample{{Name: "udp4", Up: true, Rate: 1e6}}}
	for i := range 12 {
		if _, err := s.Schedule(plan, now, uint64(i+1), make([]byte, 1200)); err != nil {
			t.Fatal(err)
		}
	}
	after := now.Add(5 * time.Millisecond)
	for _, id := range []uint32{1, 2} {
		plan.Flow = id
		got, err := s.Schedule(plan, after, uint64(id+12), make([]byte, 80))
		if err != nil || got[0].Priority != (id == 2) || got[0].At.Equal(after) != (id == 2) {
			t.Fatal("incorrect priority", id, err)
		}
	}
}

func TestParallelWireAccounting(t *testing.T) {
	for _, size := range []int{defaultShardBytes, defaultShardBytes + 1, 1201, MaxPayload} {
		var selector Selector
		var s Pacer
		p := selector.Choose([]Sample{
			{Name: "udp4", Up: true, RTT: 24, MinRTT: 24, Rate: 4e6},
			{Name: "udp4#2", Up: true, RTT: 24, MinRTT: 24, Rate: 4e6},
		}, true, true)
		data := make([]byte, size)
		now := time.Unix(20, 0)
		var batch Batch
		for i := range 2000 {
			p.Flow = uint32(i%32) + 1
			now = now.Add(320 * time.Microsecond)
			packets, err := s.ScheduleInto(&batch, p, now, uint64(i+1), data, nil)
			if err != nil {
				t.Fatalf("%d bytes, packet %d: %v", size, i, err)
			}
			if s.accepted != s.packets*WireBytes(packets) || s.bytes != s.accepted {
				t.Fatal("inconsistent demand or admission", size, s.accepted, s.bytes)
			}
		}
	}
}

func TestIndependentWritersAvoidGlobalClock(t *testing.T) {
	a := Sample{Name: "udp4", Up: true, MinRTT: 20, RTT: 21, Delivery: 1e6, Rate: 2e6}
	b := a
	b.Name = "udp4#2"
	b.Queue, b.Jitter = 8, 9
	if budget := measureParallel([]Sample{a, b}); budget != (parallelBudget{}) {
		t.Fatal("similar propagation delay coupled idle writers", budget)
	}
	b.Queue = 12
	if budget := measureParallel([]Sample{a, b}); !budget.backlogged || budget.drain != 0 {
		t.Fatal("one backlogged writer must not impose a group drain", budget)
	}
}

func TestFeedbackQueueEvidence(t *testing.T) {
	for _, tc := range []struct {
		name  string
		burst int
		queue float64
		want  time.Duration
	}{
		{"udp4", 1, 20, ReportInterval},
		{"udp6", 2, 2, ReportInterval},
		{"udp4#2", 2, 20, MinReportInterval},
		{"tcp4#2", 0, 20, MinReportInterval},
		{"tcp6", 0, 2, ReportInterval},
	} {
		var c FeedbackClock
		v := Sample{Name: tc.name, Up: true, RTT: 44, MinRTT: 40, Jitter: 8}
		f := Report{Delivery: 1e6, Queue: tc.queue, Jitter: 4, Burst: tc.burst}
		if c.Next(v, f, true) != ReportInterval || c.Next(v, f, true) != tc.want {
			t.Errorf("unexpected cadence for %+v", tc)
		}
		if c.Next(v, f, false) != ReportInterval {
			t.Fatal("a single path shortened its delay measurement")
		}
		if c.Next(v, Report{}, true) != ReportInterval || c.Next(v, f, true) != ReportInterval {
			t.Fatal("stale load carried across idle period")
		}
	}
}

func TestFlowShareUsesReturnTrip(t *testing.T) {
	now := time.Unix(200, 0)
	p := Plan{Flow: 3, Paths: []Sample{
		{Name: "udp4", Up: true, RTT: 100, Rate: 1e6},
		{Name: "udp6", Up: true, RTT: 150, Rate: 1.25e6},
	}}
	s := Pacer{flows: new(flowTable)}
	// At a 150 ms report interval the slower path provides more service
	// over the full feedback horizon, even after accounting for its skew.
	if got := s.assignFlow(&p, now, p.affinityWindow()); got != "udp6" {
		t.Fatalf("unnecessary path discount: %s", got)
	}
	p.Paths[1].Rate = p.Paths[0].Rate
	if got := s.assignFlow(&p, now, p.affinityWindow()); got != "udp4" {
		t.Fatalf("ignored response skew: %s", got)
	}
}
