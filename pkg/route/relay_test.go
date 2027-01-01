package route

import (
	"testing"
	"time"
)

func TestRelayPreference(t *testing.T) {
	h := Hop{}.Connect("B", Leg{16, 12}, Leg{18, 14}, "")
	if h.Prefer(Leg{}, "").Via != "B" || h.Prefer(Leg{150, 100}, "").Via != "B" || h.Prefer(Leg{50, 30}, "").Via != "" {
		t.Fatal("direct preference")
	}
	if h.Prefer(Leg{58, 40}, "B").Via != "B" || h.Prefer(Leg{32, 30}, "B").Via != "" {
		t.Fatal("hysteresis")
	}
	if (Hop{}).Connect("C", Leg{12, 12}, Leg{}, "").Via != "" {
		t.Fatal("missing leg")
	}
}

func TestBusyHelper(t *testing.T) {
	now := time.Now()
	plan := Plan{Primary: "udp6", Paths: []Sample{{Name: "udp6", RTT: 15, Rate: 20000}}}
	s := Pacer{last: now, demand: 18000}
	congested := s.RelayLeg(plan, now)
	idle := s.RelayLeg(plan, now.Add(time.Second))
	best := Hop{}.Connect("B", idle, congested, "").Connect("C", idle, idle, "")
	if best.Via != "C" || congested.Cost <= idle.Cost {
		t.Fatal("busy member preferred")
	}
}

func TestRelayLegRequiresPressureToWithdraw(t *testing.T) {
	now := time.Now()
	plan := Plan{Primary: "udp4", Paths: []Sample{{Name: "udp4", Rate: 25000, Delivery: 24000, RTT: 15, Up: true}}}
	busy := Pacer{last: now, demand: 40000}
	if cost := busy.RelayLeg(plan, now).Cost; cost > plan.Leg().Cost+10 || cost <= 0 {
		t.Fatal("healthy helper penalized", cost)
	}
	plan.Paths[0].Loss = .35
	if busy.RelayLeg(plan, now).Cost <= 0 {
		t.Fatal("loss alone disconnected helper")
	}
	plan.Paths[0].Queue = 16
	if busy.RelayLeg(plan, now).Cost != 0 || plan.Leg().Cost == 0 {
		t.Fatal("busy helper offered or direct path withdrawn")
	}
	if busy.RelayLeg(plan, now.Add(time.Second)).Cost == 0 {
		t.Fatal("stale load")
	}
}

func TestLoadPenalty(t *testing.T) {
	if LoadPenalty(LastSlot, 1) > HopHysteresis {
		t.Fatal("estimated load exceeds the switching margin")
	}
	if LoadPenalty(0, 8) != 0 || LoadPenalty(8, 8) != 0 {
		t.Fatal("expected zero penalty at or below threshold")
	}
	if got := LoadPenalty(12, 8); got != 2.0 {
		t.Fatalf("got %v want 2.0", got)
	}
}
