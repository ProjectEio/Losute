package route

import (
	"errors"
	"testing"
	"time"
)

func TestUnlimitedRelayAndRecovery(t *testing.T) {
	at := time.Unix(1, 0)
	var b RelayBudget
	if !b.Take(at, 4096, 8) || b.Take(at, 1, 8) || !b.Blocked(at) {
		t.Fatal("manual limit ignored")
	}
	for range 1024 {
		if !b.Take(at, 64<<10, 0) || b.Blocked(at) {
			t.Fatal("unlimited relay retained debt")
		}
	}
	if !b.Take(at, 4096, 8) || b.Take(at, 1, 8) || b.Take(at, 1, -1) {
		t.Fatal("reapplying a limit")
	}
}

func TestUnlimitedRateBeyond100Mbps(t *testing.T) {
	var c Controller
	base := Sample{Up: true, Name: "udp6", RTT: 25}
	rate := InitialRate
	for range 16 {
		rate = c.Update(base, Report{Delivery: rate}, 0).Rate
	}
	if rate <= 12500000 {
		t.Fatal("stuck at old bandwidth limit", rate)
	}
	if got := c.Update(base, Report{}, 32000).Rate; got != 32000 {
		t.Fatal(got)
	}
	if got := c.Update(base, Report{}, 0).Rate; got != rate {
		t.Fatal("lost learned rate", got)
	}
}

func TestDataStallAndRecovery(t *testing.T) {
	var c Controller
	var picker Selector
	start := time.Unix(1, 0)
	base := Sample{Up: true, Name: "udp6", RTT: 25}
	backup := Sample{Up: true, Name: "tcp4", RTT: 60}
	for i := range 4 {
		at := start.Add(time.Duration(i) * 150 * time.Millisecond)
		c.Sent(at, 300+i)
		v := c.Feedback(at, base, Report{}, 0)
		if v.Stalled != (i == 3) {
			t.Fatal(i, v)
		}
		plan := picker.Choose([]Sample{v, backup}, true, true)
		if i == 3 && (plan.Primary != backup.Name || len(plan.Paths) != 1) {
			t.Fatal("stalled path chosen", plan)
		}
	}
	if c.CheckSize(start.Add(time.Second)) != 0 || c.CheckSize(start.Add(1200*time.Millisecond)) != 303 ||
		c.CheckSize(start.Add(1300*time.Millisecond)) != 0 {
		t.Fatal("padded check not paced")
	}
	if !c.Tick(start.Add(2*time.Second), base).Stalled {
		t.Fatal("heartbeat alone recovered path")
	}
	c.CheckPassed()
	if c.Tick(start.Add(2*time.Second), base).Stalled {
		t.Fatal("failed to recover")
	}
	for i := range 8 {
		at := start.Add(3*time.Second + time.Duration(i)*150*time.Millisecond)
		c.Sent(at, 200)
		c.Feedback(at, base, Report{}, 0)
	}
	if v := c.Feedback(start.Add(5*time.Second), base, Report{Delivery: 4096}, 0); v.Stalled {
		t.Fatal("ignored delivery")
	}
}

func TestFastFailoverNeedsIndependentEvidence(t *testing.T) {
	start := time.Unix(20, 0)
	for _, tc := range []struct {
		name              string
		rtt, jitter, loss float64
		writes            int
		missing, fast     bool
	}{
		{"stable", 18, 2, 0, 6, false, true},
		{"unmeasured", 0, 0, 0, 6, false, false},
		{"few writes", 18, 2, 0, 5, false, false},
		{"missing report", 18, 2, 0, 12, true, false},
		{"slow", 100, 2, 0, 10, false, false},
		{"RTT budget", 74, 9, 0, 10, false, false},
		{"loss", 18, 2, .04, 10, false, false},
		{"jitter", 18, 16, 0, 10, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c Controller
			base := Sample{Up: true, RTT: tc.rtt, Jitter: tc.jitter, Loss: tc.loss}
			for i := range tc.writes {
				c.Sent(start.Add(time.Duration(i)*time.Millisecond), 320+i)
			}
			if c.Feedback(start.Add(120*time.Millisecond), base, Report{}, 0).Stalled {
				t.Fatal("single report")
			}
			if tc.missing {
				c.MissingFeedback()
			}
			at := start.Add(230 * time.Millisecond)
			if got := c.Feedback(at, base, Report{}, 0).Stalled; got != tc.fast {
				t.Fatalf("rapid quarantine got %v want %v", got, tc.fast)
			}
			if !tc.fast {
				return
			}
			c.Sent(at.Add(5*time.Millisecond), 42)
			if c.CheckSize(at.Add(149*time.Millisecond)) != 0 {
				t.Fatal("early probe")
			}
			for i := range 3 {
				check := at.Add(150*time.Millisecond + time.Duration(i)*time.Second)
				if c.CheckSize(check) != 325 || c.CheckSize(check.Add(999*time.Millisecond)) != 0 {
					t.Fatal("unexpected probe size or frequency", i)
				}
			}
			if !c.Tick(at.Add(7*time.Second), base).Stalled || c.Tick(at.Add(15*time.Second), base).Stalled {
				t.Fatal("repeated failures must extend cooldown only up to the retry deadline")
			}
		})
	}
}

func TestNoFalseStallWhileIdleOrFeedbackMissing(t *testing.T) {
	var c Controller
	base := Sample{Up: true, RTT: 250, Jitter: 50}
	start := time.Unix(10, 0)
	for i := range 100 {
		at := start.Add(time.Duration(i) * 150 * time.Millisecond)
		if c.Feedback(at, base, Report{}, 0).Stalled {
			t.Fatal("idle")
		}
	}
	for i := range 100 {
		at := start.Add(20*time.Second + time.Duration(i)*150*time.Millisecond)
		c.Sent(at, 100)
		if c.Tick(at, base).Stalled {
			t.Fatal("missing feedback")
		}
	}
	c.CheckPassed()
	for i := range 6 {
		at := start.Add(40*time.Second + time.Duration(i)*150*time.Millisecond)
		c.Sent(at, 100)
		if c.Feedback(at, base, Report{}, 0).Stalled {
			t.Fatal("long RTT")
		}
	}
}

func TestCorrelatedPressure(t *testing.T) {
	now := time.Unix(10, 0)
	var g UplinkGuard
	var p Pressure
	plan := Plan{Primary: "udp6", Paths: []Sample{{Name: "udp6", Up: true}}, K: 2, M: 1, Duplicate: true, Ceiling: 50000}
	for _, s := range []Sample{{Queue: 80, Up: true}, {Queue: 90, Delivery: 100}, {Queue: 20, Delivery: 2000, Up: true}} {
		p.Add(now, s)
	}
	g.Observe(p)
	if g.Active(now) {
		t.Fatal("one active queue")
	}
	p.Add(now, Sample{Queue: 25, Delivery: 8000, Up: true})
	g.Observe(p)
	v := g.Apply(now, plan)
	if !v.Brake || v.Duplicate || v.K != 1 || v.M != 0 || v.Ceiling != plan.Ceiling || !plan.Duplicate {
		t.Fatal(v)
	}
	if g.Active(now.Add(3*time.Second)) || !g.Apply(now.Add(3*time.Second), plan).Duplicate {
		t.Fatal("permanent restriction")
	}
}

func TestRisingRTTStagesRepairsAndAvoidsHOL(t *testing.T) {
	now := time.Unix(1, 0)
	v := Sample{Up: true, MinRTT: 20, RTT: 60, Jitter: 30, Delivery: 8000}
	var pressure Pressure
	var g UplinkGuard
	pressure.Add(now, v)
	g.Observe(pressure)
	if g.Cautious(now) {
		t.Fatal("ordinary jitter should not throttle repairs")
	}
	v.Jitter = 5
	pressure.Add(now, v)
	g.Observe(pressure)
	plan := Plan{Primary: "udp6", K: 1, M: 1, Duplicate: true, Paths: []Sample{
		{Name: "udp6", RTT: 25}, {Name: "udp4", RTT: 35}, {Name: "tcp6", RTT: 42},
	}}
	p := g.Apply(now, plan)
	if !p.Cautious || p.Brake || p.Duplicate || !plan.Duplicate {
		t.Fatal("incorrect early response", p)
	}
	var s Pacer
	for i := range 6 {
		pkts, err := s.Schedule(p, now.Add(time.Duration(i)*40*time.Millisecond), uint64(i+1), []byte{1})
		want := 2
		if i%3 == 2 {
			want = 1
		}
		if err != nil || len(pkts) != want {
			t.Fatal("repair cadence", i, pkts, err)
		}
	}
	if got := g.Apply(now.Add(4*time.Second), plan); got.Cautious || !got.Duplicate {
		t.Fatal("failed to release", got)
	}
	// A short but lossy TCP path should still be usable when UDP is busy.
	p = Plan{Primary: "tcp4", K: 1, Cautious: true, Paths: []Sample{
		{Name: "tcp4", RTT: 20, Jitter: 6, Loss: .12}, {Name: "udp4", RTT: 70},
	}}
	var pacer Pacer
	pkts, err := pacer.Schedule(p, now, 1, []byte{1})
	if err != nil || pkts[0].Path != "udp4" {
		t.Fatal("HOL risk ignored", pkts, err)
	}
	// The extra delay preference must yield to spare capacity under load.
	loaded := Pacer{demand: InitialRate * .6, window: now, last: now}
	pkts, err = loaded.Schedule(p, now, 1, []byte{1})
	if err != nil || pkts[0].Path != "tcp4" {
		t.Fatal("delay preference prevented striping at high load", pkts, err)
	}
	freeSlots := func(name string) int {
		if name == "udp4" {
			return 0
		}
		return 1
	}
	pkts, err = pacer.ScheduleInto(nil, p, now, 2, []byte{1}, freeSlots)
	if err != nil || pkts[0].Path != "tcp4" {
		t.Fatal("no TCP fallback", pkts, err)
	}
}

func TestMeasuredLossAndDelayExtendGuard(t *testing.T) {
	now := time.Unix(1, 0)
	var g UplinkGuard
	var p Pressure
	for _, name := range []string{"udp4", "tcp6"} {
		var c Controller
		v := c.Update(Sample{Name: name, Up: true, Loss: .01}, Report{Queue: 26, Loss: .4, Jitter: 24, Delivery: 5000}, 0)
		if v.Queue != 0 || !v.tailDrop {
			t.Fatal("expected jitter to mask excess delay", v)
		}
		p.Add(now, v)
	}
	g.Observe(p)
	g.Observe(Pressure{latest: now.Add(10 * time.Millisecond), queued: 2})
	if !g.Active(now.Add(time.Second)) || g.Active(now.Add(2*time.Second)) {
		t.Fatal("recovery window")
	}
}

func TestStallCooldownAndDownTransition(t *testing.T) {
	at := time.Unix(5, 0)
	s := Sample{Up: true, RTT: 10}
	var c Controller
	for _, wait := range []time.Duration{6 * time.Second, 12 * time.Second} {
		for range 4 {
			c.Sent(at, 300)
			c.Feedback(at, s, Report{}, 0)
			at = at.Add(150 * time.Millisecond)
		}
		at = at.Add(wait - 150*time.Millisecond)
		if !c.Tick(at.Add(-time.Millisecond), s).Stalled || c.Tick(at, s).Stalled {
			t.Fatal("unexpected cooldown", wait)
		}
	}
	c.Tick(at, Sample{})
	if c.CheckSize(at) != 0 || c.health.failures != 0 {
		t.Fatal("old state survived reconnect")
	}
}

func TestNoStallFromLostReportDuringIdle(t *testing.T) {
	var c Controller
	base := Sample{Up: true, RTT: 20}
	at := time.Unix(1500, 0)
	for i := range 3 {
		c.Sent(at.Add(time.Duration(i)*time.Millisecond), 320)
	}
	// The report covering the entire burst was lost. Later reports cover
	// an idle sender and cannot prove that this burst disappeared.
	c.Tick(at.Add(230*time.Millisecond), base)
	for i := range 4 {
		if c.Feedback(at.Add(time.Duration(i+2)*150*time.Millisecond), base, Report{}, 0).Stalled {
			t.Fatal("lost report followed by idle reports caused false quarantine")
		}
	}
}

func TestReceiverAgesLossAfterBlackhole(t *testing.T) {
	var r Receiver
	start := time.Unix(100, 0)
	r.Snapshot(start)
	for i := range 10 {
		at := start.Add(time.Duration(i+1) * 10 * time.Millisecond)
		r.Observe(uint64(i+1), at.UnixMicro()-10000, 400, at)
	}
	r.Snapshot(start.Add(150 * time.Millisecond))
	at := start.Add(6 * time.Second)
	r.Snapshot(at)
	for i := range 5 {
		r.Observe(uint64(180+i), at.UnixMicro()-30000, 400, at)
	}
	r.Observe(8, at.UnixMicro(), 500, at)
	v := r.Snapshot(at.Add(200 * time.Millisecond))
	if v.Loss != 0 || v.Queue != 0 || v.Jitter != 0 || v.Delivery != 10000 {
		t.Fatalf("stale blackout history or late packet %+v", v)
	}
	for i := range 5 {
		r.Observe(uint64(186+i), at.UnixMicro(), 320, at.Add(300*time.Millisecond))
	}
	if v = r.Snapshot(at.Add(450 * time.Millisecond)); v.Loss <= 0 || v.Burst != 1 {
		t.Fatal("new gaps hidden after recovery", v)
	}
}

func TestSparseFlowRetainsIndividualLoss(t *testing.T) {
	var r Receiver
	start := time.Unix(17, 0)
	for i := range 9 {
		if i == 2 {
			continue
		}
		at := start.Add(time.Duration(i) * 3 * time.Second)
		r.Observe(uint64(i+1), at.UnixMicro()-1000, 32, at)
	}
	v := r.Snapshot(start.Add(30 * time.Second))
	if v.Burst != 1 || v.Loss < .16 || v.Loss > .17 {
		t.Fatalf("sparse data hid a single loss: %+v", v)
	}
}

func TestEarlyQueueRequiresTwoHealthyLowJitterPaths(t *testing.T) {
	now := time.Unix(300, 0)
	quiet := Sample{Up: true, Queue: 8, Delivery: 12000, Jitter: 2}
	for _, tc := range []struct {
		name  string
		other Sample
		brake bool
	}{
		{"same trend", quiet, true},
		{"ordinary jitter", Sample{Up: true, Queue: 12, Delivery: 12000, Jitter: 10}, false},
		{"loss despite jitter", Sample{Up: true, Queue: 8, Delivery: 12000, Jitter: 16, Loss: .2}, true},
		{"empty writer", Sample{Up: true, Queue: 20}, false},
		{"stalled writer", Sample{Up: true, Queue: 20, Delivery: 12000, Stalled: true}, false},
		{"below threshold", Sample{Up: true, Queue: 7, Delivery: 12000}, false},
	} {
		var p Pressure
		p.Add(now, quiet)
		p.Add(now, tc.other)
		var g UplinkGuard
		g.Observe(p)
		if g.Active(now) != tc.brake || g.Active(now.Add(750*time.Millisecond)) {
			t.Errorf("%s: unexpected brake window %+v", tc.name, g)
		}
	}
}

func TestSharedQueueDraining(t *testing.T) {
	now := time.Unix(330, 0)
	plan := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4", Up: true, Rate: 1e6}}, K: 1, M: 1, Duplicate: true}
	queue := Sample{Queue: 24, Delivery: 40000, Up: true, Jitter: 3}
	var g UplinkGuard
	var p Pressure
	p.Add(now, queue)
	noisy := queue
	noisy.Jitter = 18
	p.Add(now, noisy)
	g.Observe(p)
	if v := g.Apply(now, plan); !v.Brake || v.draining {
		t.Fatal("independent jitter caused shared drain")
	}
	p.Add(now, queue)
	g.Observe(p)
	if !g.Apply(now, plan).draining {
		t.Fatal("missed shared queue")
	}
	for _, ceiling := range []float64{0, 10000} {
		plan.Ceiling = ceiling
		v := g.Apply(now, plan)
		pacer := Pacer{demand: 50000, admitted: 50000, window: now, last: now}
		if _, err := pacer.Schedule(v, now, 1, make([]byte, 900)); err != nil {
			t.Fatal(err)
		}
		if pacer.lastCap <= 0 || pacer.lastCap >= pacer.demand || ceiling != 0 && pacer.lastCap > ceiling {
			t.Fatal("incorrect drain cap", pacer.lastCap)
		}
		if _, err := pacer.Schedule(v, now.Add(time.Millisecond), 2, make([]byte, 900)); !errors.Is(err, ErrBusy) {
			t.Fatal("accepted an update behind a long queue", err)
		}
	}
	if v := g.Apply(now.Add(300*time.Millisecond), plan); v.draining || !v.Brake {
		t.Fatal("drain did not expire first")
	}
	if v := g.Apply(now.Add(time.Second), plan); v.Brake || !v.Duplicate {
		t.Fatal("redundancy not restored")
	}
}

func TestTemporaryBackupBeforeOutageConfirmation(t *testing.T) {
	now := time.Unix(180, 0)
	var c Controller
	var selector Selector
	udp := Sample{Name: "udp4", Up: true, RTT: 18, Jitter: 2}
	tcp := Sample{Name: "tcp6", Up: true, RTT: 26}
	plan := func(v Sample) Plan { return selector.Choose([]Sample{v, tcp}, true, true) }
	for i := range 3 {
		c.Sent(now.Add(time.Duration(i)*15*time.Millisecond), 400)
	}
	if p := plan(c.Feedback(now.Add(45*time.Millisecond), udp, Report{}, 0)); p.Duplicate {
		t.Fatal("premature duplication")
	}
	at := now.Add(120 * time.Millisecond)
	v := c.Feedback(at, udp, Report{}, 0)
	p := plan(v)
	if v.Stalled || !p.Duplicate || p.Primary != udp.Name {
		t.Fatal("lost provisional primary or backup", p)
	}
	var pacer Pacer
	packets, err := pacer.Schedule(p, at, 1, []byte("data"))
	if err != nil || len(packets) != 2 || packets[0].Path == packets[1].Path {
		t.Fatal("did not use standby", packets, err)
	}
	if p := plan(c.Feedback(at.Add(100*time.Millisecond), udp, Report{Delivery: 8000}, 0)); p.Duplicate {
		t.Fatal("continued after confirmed delivery")
	}
	if p := plan(c.Tick(at.Add(time.Second), v)); p.Duplicate {
		t.Fatal("carried through missing feedback")
	}
	v.Queue = 25
	if p := plan(v); p.Duplicate {
		t.Fatal("increased pressure on an overloaded link")
	}
}

func TestGuardUsesFeedbackTime(t *testing.T) {
	start := time.Unix(700, 0)
	delivery := func(ms int, queue float64) Pressure {
		var p Pressure
		for range 2 {
			p.Add(start.Add(time.Duration(ms)*time.Millisecond), Sample{Up: true, Delivery: 4096, Queue: queue})
		}
		return p
	}
	var g UplinkGuard
	blocked := delivery(0, 18)
	g.Observe(blocked)
	clean := delivery(100, 0)
	for range 12 {
		g.Observe(clean)
	}
	if !g.Active(start.Add(300 * time.Millisecond)) {
		t.Fatal("reused feedback lifted the brake")
	}
	g.Observe(Pressure{})
	g.Observe(Pressure{})
	g.Observe(delivery(300, 0))
	g.Observe(blocked) // older path becomes visible after a different one leaves
	g.Observe(delivery(449, 0))
	if !g.Active(start.Add(449 * time.Millisecond)) {
		t.Fatal("idle time counted as confirmed recovery")
	}
	g.Observe(delivery(450, 0))
	if g.Active(start.Add(450 * time.Millisecond)) {
		t.Fatal("fresh clean windows did not release the brake")
	}
}

func TestGuardNeverIncreasesParity(t *testing.T) {
	start := time.Unix(705, 0)
	lossy := Sample{Up: true, Delivery: 4096, Queue: 9, Jitter: 12, Loss: .2}
	plan := Plan{Primary: "udp4", Paths: []Sample{lossy}, K: 4, M: 3, Duplicate: true}
	var g UplinkGuard
	apply := func(at time.Time, s Sample, v Plan) Plan {
		var p Pressure
		p.Add(at, s)
		p.Add(at, s)
		g.Observe(p)
		return g.Apply(at, v)
	}
	if v := apply(start, lossy, plan); !v.Brake || v.K != 4 || v.M != 1 || v.Duplicate {
		t.Fatal("unexpected repair ratio", v)
	}
	unprotected := plan
	unprotected.dropRedundancy()
	if v := apply(start, lossy, unprotected); v.M != 0 || v.Duplicate {
		t.Fatal("created a repair", v)
	}
	buffered := lossy
	buffered.Jitter, buffered.Queue = 2, 15
	if v := apply(start, buffered, plan); !v.draining || v.K != 1 || v.M != 0 || v.Duplicate {
		t.Fatal("shared queue", v)
	}
	tail := lossy
	tail.tailDrop = true
	if v := apply(start, tail, plan); v.M != 0 || v.Duplicate {
		t.Fatal("tail drops", v)
	}
	if v := apply(start.Add(time.Second), lossy, plan); v.M != 0 {
		t.Fatal("forgot earlier tail drops", v)
	}
	if v := apply(start.Add(1500*time.Millisecond), lossy, plan); v.M != 1 || v.K != 4 {
		t.Fatal("strict deadline did not expire", v)
	}
}
