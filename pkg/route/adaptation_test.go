package route

import (
	"errors"
	"math"
	"testing"
	"time"
)

func TestLossAccountingAcrossReuse(t *testing.T) {
	var w receiveWindow
	const total = 6*seenBits + 3
	// This run straddles the last eviction before the report. Its two
	// halves must combine into one burst even after multiple ring turns.
	const boundary = total - seenBits
	for i := uint64(1); i <= total; i++ {
		if i > boundary-10 && i <= boundary+10 {
			continue
		}
		if !w.accept(i) || w.accept(i) {
			t.Fatalf("duplicate accounting at %d", i)
		}
	}
	f := w.report()
	if f.Burst != 20 || math.Abs(f.Loss-20.0/(total-3)) > 1e-12 || f.Reordered != 0 {
		t.Fatal(f)
	}
	if w.accept(1) {
		t.Fatal("retired slot reused as a fresh packet")
	}
	for i := uint64(total + 1); i <= total+seenBits; i++ {
		w.accept(i)
	}
	if got := w.report(); got.Burst != 0 || got.Loss != 0 {
		t.Fatal("carried prefix", got)
	}
}

func TestLossAccountingDiscontinuity(t *testing.T) {
	var w receiveWindow
	w.accept(1)
	w.accept(math.MaxUint64)
	f := w.report()
	if f.Burst != math.MaxUint8 || f.Loss < .99 || f.Loss > 1 || w.accept(math.MaxUint64) {
		t.Fatal(f)
	}
}

func TestPressureAndSymmetricPropagation(t *testing.T) {
	for _, tc := range []struct {
		name string
		rtt  float64
		cut  bool
	}{
		{"propagation", 120, false}, {"forward queue", 70, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Controller
			now := time.Unix(10, 0)
			v := Sample{Up: true, Name: "udp4", RTT: 20, MinRTT: 20}
			c.Feedback(now, v, Report{}, 0)
			for range 7 {
				c.Sent(now, 1200)
			}
			v.RTT = tc.rtt
			r := c.Feedback(now.Add(ReportInterval), v, Report{Delivery: 59000, Queue: 50, Standing: 50}, 0)
			if (r.Rate < InitialRate) != tc.cut || (r.Queue > 0) != tc.cut {
				t.Fatal(r)
			}
		})
	}
}

func TestResumeRequiresRecentDelivery(t *testing.T) {
	now := time.Unix(120, 0)
	for _, gap := range []time.Duration{ReportInterval * 2, PathIdle + ReportInterval} {
		var c Controller
		v := Sample{Name: "udp6", Up: true, MinRTT: 20, RTT: 20}
		for i := range 6 {
			now = now.Add(ReportInterval)
			c.Feedback(now, v, Report{Delivery: InitialRate * float64(i+1)}, 0)
		}
		confirmed := min(c.smoothed.Rate, c.smoothed.Delivery)
		if confirmed <= InitialRate {
			t.Fatal("setup failed")
		}
		c.Tick(now.Add(ReportInterval), Sample{Name: v.Name})
		got := c.Tick(now.Add(gap), v)
		want := InitialRate
		if gap < PathIdle {
			want = confirmed
		}
		if got.Rate != want {
			t.Fatalf("gap %v got %g want %g", gap, got.Rate, want)
		}
	}
}

func TestFlowReservationCommitsOnlyOnSuccess(t *testing.T) {
	var p Pacer
	at := time.Unix(200, 0)
	plan := Plan{Primary: "udp4", K: 1, Flow: 33, Paths: []Sample{{Name: "udp4", Up: true, Rate: 1e6}}}
	payload := make([]byte, 1200)
	if _, err := p.ScheduleInto(nil, plan, at, 1, payload, func(string) int { return 0 }); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if p.accepted != 0 || p.flows != nil || p.bytes == 0 {
		t.Fatal("rejected traffic changed reservations or disappeared from demand")
	}
	frames, err := p.Schedule(plan, at, 2, payload)
	if err != nil {
		t.Fatal(err)
	}
	if p.accepted != WireBytes(frames) || p.flows.slot(plan.Flow).path != plan.Primary {
		t.Fatal("missing binding or byte debt")
	}
	before := p.flows.slot(plan.Flow).binding
	if _, err := p.ScheduleInto(nil, plan, at.Add(time.Millisecond), 3, payload, func(string) int { return 0 }); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	if p.flows.slot(plan.Flow).binding != before {
		t.Fatal("rejection extended an existing binding")
	}
}

func TestFeedbackClockTracksLoadAndRoundTrip(t *testing.T) {
	var c FeedbackClock
	v := Sample{Up: true, RTT: 24}
	f := Report{Delivery: 1e6}
	if got := c.Next(v, f, false); got != ReportInterval {
		t.Fatal("single burst changed cadence", got)
	}
	for _, tc := range []struct {
		rtt  float64
		want time.Duration
	}{{24, MinReportInterval}, {35, 2 * MinReportInterval}, {75, ReportInterval}} {
		v.RTT = tc.rtt
		if got := c.Next(v, f, false); got != tc.want {
			t.Fatalf("rtt %.1f got %v", v.RTT, got)
		}
	}
	if c.Next(v, Report{}, false) != ReportInterval {
		t.Fatal("idle acceleration")
	}
}
