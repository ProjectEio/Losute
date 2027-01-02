package heartbeat

import (
	"testing"
	"time"

	"losute/pkg/route"
)

func TestPongMatchesExactlyOnce(t *testing.T) {
	now := time.Now()
	m := New(now, route.Sample{})
	seq := m.Ping(now, false)
	if m.Pong(seq+1, now) || !m.Pong(seq, now) || m.Pong(seq, now) {
		t.Fatal("unmatched pong")
	}
	if !m.Sample.Up || m.Sample.RTT <= 0 || m.Sample.MinRTT != m.Sample.RTT {
		t.Fatal("sub-tick pong interpreted as unmeasured", m.Sample)
	}
}

func TestProbeTimeoutAccounting(t *testing.T) {
	for _, padded := range []bool{false, true} {
		now := time.Now()
		start := now.Add(-2 * time.Second)
		m := New(start, route.Sample{Up: true})
		seq := m.Ping(start, padded)
		m.Ping(now, false)
		if m.Pong(seq, now) || m.seq-m.retired != 1 || (m.Sample.Loss == 0) != padded {
			t.Fatalf("padded=%v, loss=%v pending=%v", padded, m.Sample.Loss, m.pending)
		}
	}
}

func TestReusedFlightRejectsOldReply(t *testing.T) {
	start := time.Unix(100, 0)
	m := New(start, route.Sample{Up: true})
	old := m.Ping(start, false)
	at := start
	var next uint64
	for range flightSlots {
		at = at.Add(Interval)
		next = m.Ping(at, false)
	}
	if m.Sample.Up || m.Pong(old, at) || !m.Pong(next, at.Add(50*time.Millisecond)) || !m.Sample.Up {
		t.Fatal("expired reply consumed the live heartbeat")
	}
}

func TestReorderedReplyDoesNotRefreshPath(t *testing.T) {
	start := time.Unix(100, 0)
	m := New(start, route.Sample{Up: true, RTT: 200})
	first := m.Ping(start, false)
	at := start.Add(Interval)
	second := m.Ping(at, false)
	now := at.Add(200 * time.Millisecond)
	m.Pong(second, now)
	if !m.Pong(first, now.Add(250*time.Millisecond)) || !m.Last.Equal(now) || m.Sample.RTT != 200 || m.Sample.Jitter != 0 {
		t.Fatal("old reply overwrote current path timing")
	}
}

func TestDelayedHeartbeatPrecedesFailure(t *testing.T) {
	now := time.Unix(100, 0)
	m := New(now, route.Sample{Up: true, RTT: 20, MinRTT: 20})
	m.Pong(m.Ping(now, false), now.Add(20*time.Millisecond))
	m.Ping(now.Add(Interval), false)
	third := m.Ping(now.Add(2*Interval), false)
	if !m.Sample.Up || !m.Sample.Late {
		t.Fatal("expected early protection before declaring loss", m.Sample)
	}
	m.Pong(third, now.Add(2*Interval+20*time.Millisecond))
	m.Ping(now.Add(3*Interval), false)
	if m.Sample.Late || !m.Sample.Up {
		t.Fatal("an older gap overrode a fresh response")
	}
	m.Ping(now.Add(8*Interval), false)
	if m.Sample.Up || m.Sample.Late {
		t.Fatal("missing replies never retired path")
	}
}

func TestFeedbackInterval(t *testing.T) {
	sample := route.Sample{Up: true, RTT: 4, Jitter: 1}
	w := New(time.Unix(0, 0), sample)
	for i, step := range []struct {
		delivery float64
		want     time.Duration
	}{
		{0, Interval},
		{route.InitialRate / 2, Interval},
		{route.InitialRate, growthInterval},
		{route.InitialRate * 2, growthInterval},
		{route.InitialRate * 2, Interval},
		{0, Interval},
	} {
		if got := w.FeedbackInterval(w.start, route.Report{Delivery: step.delivery}, 1, false); got != step.want {
			t.Fatalf("step %d: got %v, want %v", i, got, step.want)
		}
	}
}

func TestDualRateIdleHeartbeat254Nodes(t *testing.T) {
	start := time.Unix(100, 0)
	w := New(start, route.Sample{Up: true, RTT: 20, MinRTT: 20, Jitter: 2})
	w.Pong(w.Ping(start, false), start.Add(20*time.Millisecond))

	// Small room stays at standard 150ms even when idle.
	later := start.Add(route.PathIdle + time.Second)
	if got := w.FeedbackInterval(later, route.Report{}, 4, false); got != Interval {
		t.Fatalf("small room idle interval=%v want %v", got, Interval)
	}
	// 254-node room relaxes idle peers to 750ms (80% control traffic reduction).
	if got := w.FeedbackInterval(later, route.Report{}, 253, false); got != IdleInterval {
		t.Fatalf("254-node idle interval=%v want %v", got, IdleInterval)
	}
	// Idle 750ms heartbeat must not falsely mark a healthy path down.
	w.Pong(w.Ping(later, false), later.Add(20*time.Millisecond))
	w.Ping(later.Add(IdleInterval), false)
	if !w.Sample.Up {
		t.Fatal("idle 750ms cadence falsely marked healthy path down")
	}
	// Resuming data traffic immediately restores active 150ms cadence.
	w.Written(later.Add(IdleInterval))
	if got := w.FeedbackInterval(later.Add(IdleInterval+100*time.Millisecond), route.Report{Delivery: 50000}, 253, false); got != Interval {
		t.Fatalf("active peer interval=%v want %v", got, Interval)
	}
}

func TestFeedbackRequiresHealthyPath(t *testing.T) {
	sample := route.Sample{Up: true, RTT: 4, Jitter: 1}
	// A higher delivery rate alone must not override delay or loss.
	for _, tc := range []struct {
		name   string
		change func(*route.Sample, *route.Report)
	}{
		{"offline", func(v *route.Sample, _ *route.Report) { v.Up = false }},
		{"unmeasured", func(v *route.Sample, _ *route.Report) { v.RTT = 0 }},
		{"long RTT", func(v *route.Sample, _ *route.Report) { v.RTT = 65 }},
		{"unstable", func(v *route.Sample, _ *route.Report) { v.Jitter = 12 }},
		{"late", func(v *route.Sample, _ *route.Report) { v.Late = true }},
		{"heartbeat loss", func(v *route.Sample, _ *route.Report) { v.Loss = .1 }},
		{"data loss", func(_ *route.Sample, r *route.Report) { r.Loss = .03 }},
		{"jitter", func(_ *route.Sample, r *route.Report) { r.Jitter = 5 }},
		{"queued", func(_ *route.Sample, r *route.Report) { r.Queue = 10 }},
		{"reordered", func(_ *route.Sample, r *route.Report) { r.Reordered = 1 }},
	} {
		w := New(time.Unix(0, 0), sample)
		report := route.Report{Delivery: route.InitialRate * 2}
		tc.change(&w.Sample, &report)
		if got := w.FeedbackInterval(w.start, report, 1, false); got != Interval {
			t.Errorf("%s accelerated to %v", tc.name, got)
		}
	}
}

func TestFastFeedbackRetainsLateReplies(t *testing.T) {
	start := time.Unix(0, 0)
	w := New(start, route.Sample{Up: true, RTT: 3})
	first := w.Ping(start, false)
	for elapsed := growthInterval; elapsed < maxTimeout; elapsed += growthInterval {
		w.Ping(start.Add(elapsed), false)
	}
	if w.Sample.Up || !w.Pong(first, start.Add(maxTimeout)) || !w.Sample.Up {
		t.Fatal("shorter sampling interval lost an outstanding heartbeat")
	}
}

func TestPropagationFloorRequiresIdle(t *testing.T) {
	now := time.Unix(10, 0)
	w := New(now, route.Sample{Up: true, MinRTT: 12})
	for range 240 {
		now = now.Add(Interval)
		w.Written(now)
		w.observeMinimum(now, 65)
	}
	if w.Sample.MinRTT != 12 {
		t.Fatal("busy path erased its queue")
	}
	for _, rtt := range []float64{62, 45, 50} {
		now = now.Add(route.PathIdle)
		w.observeMinimum(now, rtt)
	}
	if w.Sample.MinRTT != 45 {
		t.Fatal("idle path did not learn new floor", w.Sample)
	}
	w.Written(now)
	w.observeMinimum(now, 10)
	if w.Sample.MinRTT != 10 {
		t.Fatal("fresh lower RTT suppressed")
	}
}
