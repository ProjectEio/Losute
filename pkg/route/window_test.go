package route

import (
	"errors"
	"testing"
	"time"
)

func TestLossReportConsumesRetiredPrefix(t *testing.T) {
	for _, count := range []uint64{16, 3 * seenBits} {
		var w receiveWindow
		for seq := uint64(1); seq <= count; seq++ {
			if seq == 5 || seq == 6 || seq == count-1 {
				continue
			}
			w.accept(seq)
		}
		if f := w.report(); f.Burst != 2 || f.Loss <= 0 {
			t.Fatal(count, f)
		}
		if f := w.report(); f.Loss != 0 || f.Burst != 0 {
			t.Fatalf("replayed idle loss %d: %+v", count, f)
		}
		if !w.accept(count - 1) {
			t.Fatal("discarded a packet in the grace region")
		}
		if f := w.report(); f.Loss != 0 || f.Burst != 0 || f.Reordered != 1 {
			t.Fatalf("replayed loss after reordering: %+v", f)
		}
		if w.accept(5) {
			t.Fatal("accepted a retired hole")
		}
		for i := count + 1; i <= count+8; i++ {
			w.accept(i)
		}
		if f := w.report(); f.Loss != 0 || f.Burst != 0 {
			t.Fatal("counted an old prefix", f)
		}
	}
}

func TestQuietFlowKeepsOneBurst(t *testing.T) {
	now := time.Unix(101, 0)
	plan := Plan{Primary: "udp4", Flow: 15, K: 1, Paths: []Sample{{Name: "udp4", Up: true, Rate: 1e6}}}
	var s Pacer
	s.remember(&plan, now, plan.Primary)
	now = now.Add(plan.affinityWindow() + time.Millisecond)
	s.flowWindow(&plan, now, 1200, 1e6, time.Millisecond)
	s.remember(&plan, now, plan.Primary)
	if got, _ := s.flowWindow(&plan, now, 1200, 1e6, time.Millisecond); got != MaxQueue {
		t.Fatalf("quiet interval gave %v, want %v", got, MaxQueue)
	}
	s.remember(&plan, now.Add(time.Microsecond), plan.Primary)
	if got, _ := s.flowWindow(&plan, now.Add(2*time.Microsecond), 1200, 1e6, time.Millisecond); got != MaxQueue-2*time.Microsecond {
		t.Fatalf("burst shrank or renewed, got %v", got)
	}
	if got, _ := s.flowWindow(&plan, now.Add(MaxQueue), 1200, 1e6, time.Millisecond); got != time.Millisecond {
		t.Fatal("expired burst credit", got)
	}
}

func TestBindingSurvivesPeriodicFeedback(t *testing.T) {
	var s Pacer
	plan := Plan{Flow: 1, K: 1, Primary: "udp4", Paths: []Sample{{Name: "udp4", Up: true, RTT: 12, Rate: 1e6}, {Name: "udp6", Up: true, RTT: 12, Rate: 2e6}}}
	now := time.Unix(200, 0)
	s.remember(&plan, now, "udp4")
	s.demand = 4e6
	for elapsed := time.Duration(0); elapsed <= 10*ReportInterval; elapsed += 10 * time.Millisecond {
		at := now.Add(elapsed)
		if got := s.stickyPath(&plan, at); got != "udp4" {
			t.Fatalf("binding changed at %v without pressure: %s", elapsed, got)
		}
		s.remember(&plan, at, "udp4")
	}
	at := now.Add(10*ReportInterval + time.Millisecond)
	s.remember(&plan, at, "udp6")
	if path := s.stickyPath(&plan, at); path != "udp4" {
		t.Fatal("a single overflow migrated a flow", path)
	}
	if path := s.stickyPath(&plan, at.Add(plan.Paths[0].ResponseBudget())); path != "udp6" {
		t.Fatal("missing reassignment after an actual spill", path)
	}
}

func TestLossyServiceRecovery(t *testing.T) {
	const service = 2e6
	v := Sample{Up: true, Name: "udp4", RTT: 35, MinRTT: 35, Jitter: 8}
	for _, policed := range []bool{true, false} {
		c := Controller{rate: service, service: service, policed: policed, smoothed: v}
		for range 5 {
			c.Update(v, Report{Delivery: .8 * c.rate, Loss: .2}, 0)
		}
		if policed && c.rate > service*(1+probeHeadroom) {
			t.Fatal("unconfirmed service increase at a policer", c.rate)
		}
		if !policed && (c.service > 0 || c.rate <= service*(1+probeHeadroom)) {
			t.Fatal("random erasures locked growth", c.rate)
		}
	}
}

func TestFailedOffersDoNotCreateBurstCredit(t *testing.T) {
	var s Pacer
	plan := Plan{Flow: 19, K: 1, Primary: "udp4", Paths: []Sample{{Name: "udp4", Up: true, Rate: 1e6}}}
	now := time.Unix(100, 0)
	payload := make([]byte, 1200)
	if _, err := s.Schedule(plan, now, 1, payload); err != nil {
		t.Fatal(err)
	}
	for i := range 200 {
		now = now.Add(100 * time.Microsecond)
		_, err := s.ScheduleInto(nil, plan, now, uint64(i+2), payload, func(string) int { return 0 })
		if !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
	}
	if until := s.flows.slot(plan.Flow).burstUntil; !until.IsZero() {
		t.Fatal("rejections created burst credit", until)
	}
}

func TestSharedQueueRetainsProvenService(t *testing.T) {
	const delivered = 1e6
	v := Sample{Up: true, Name: "udp4", MinRTT: 30, RTT: 110, Jitter: 3}
	c := Controller{rate: delivered, service: InitialRate, loaded: true, smoothed: v,
		meter:    sendMeter{period: ReportInterval, rate: delivered},
		standing: 80, competition: competitionState{drainTime: time.Second}, previousQueue: 80}
	c.smoothed.Delivery = delivered
	f := Report{Delivery: delivered, Queue: 80, Standing: 80}
	probe := c.Update(v, f, 0)
	if !c.competition.active || c.service != delivered || probe.Rate < delivered {
		t.Fatalf("did not track measured service: %g, %g", c.service, probe.Rate)
	}
	if extra := (probe.Rate - delivered) * (ReportInterval + v.ResponseBudget()).Seconds(); extra > delivered*MaxQueue.Seconds()+1 {
		t.Fatal("probe exceeded queue allowance", extra)
	}
	f.Loss = .01
	drain := c.Update(v, f, 0)
	if drain.Rate >= delivered || drain.Rate <= InitialRate || c.competition.drainTime != 0 {
		t.Fatalf("unexpected drain after loss: %+v", drain)
	}
}

func TestForwardRecoveryUsesFreshJitter(t *testing.T) {
	v := Sample{Up: true, Name: "udp4", MinRTT: 30, RTT: 45, Jitter: 32}
	c := Controller{rate: 1e6, recent: [3]float64{1e6, 1e6, 1e6}, meter: sendMeter{rate: 1e6, period: ReportInterval}}
	f := Report{Delivery: 1e6, Jitter: 1, Queue: 1}
	clean := c.growth(v, v, f, true)
	f.Reordered = 1
	if clean <= c.growth(v, v, f, true) {
		t.Fatal("standing RTT variation prevented forward recovery")
	}
}
