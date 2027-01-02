package route

import (
	"testing"
	"time"
)

func TestParallelDemand(t *testing.T) {
	var demand ChannelDemand
	p := Plan{Primary: "udp4", Secondary: "tcp4", Flow: 1, Paths: []Sample{{Name: "udp4"}, {Name: "tcp4"}}}
	now := time.Unix(400, 0)
	if demand.Observe(p, now) || demand.Observe(p, now.Add(time.Millisecond)) {
		t.Fatal("one flow already has a standby")
	}
	p.Flow = 2
	if demand.Observe(p, now.Add(time.Second)) {
		t.Fatal("sequential flows were counted as concurrent")
	}
	p.Flow = 3
	if !demand.Observe(p, now.Add(time.Second+time.Millisecond)) {
		t.Fatal("missed overlap")
	}
	p.Secondary = ""
	if !demand.Observe(p, now.Add(2*time.Second)) {
		t.Fatal("no independent standby available")
	}
}

func TestParallelScaleGates(t *testing.T) {
	now := time.Unix(200, 0)
	var s Pacer
	plan := Plan{Primary: "udp4", K: 1, Paths: []Sample{
		{Name: "udp4", Up: true, Delivery: 500000, RTT: 10},
		{Name: "udp4#2", Up: true, Delivery: 500000, RTT: 10},
	}}
	add := func(id uint32, channel string) {
		plan.Flow = id
		s.remember(&plan, now, channel)
		s.flows.slot(id).since = now.Add(-ReportInterval)
	}
	grow := func() bool { return s.ExpandChannels(plan, "udp4", 2, now) }
	add(1, "udp4")
	add(2, "udp4#2")
	if grow() {
		t.Fatal("one writer per flow is sufficient")
	}
	add(3, "udp4")
	if !grow() || s.ExpandChannels(plan, "udp4", 3, now) {
		t.Fatal("expected exactly one new socket before validation")
	}
	plan.SharedGroup[0], plan.SharedGroup[1] = 1, 1
	if grow() {
		t.Fatal("multiplied a shared uplink")
	}
	plan.SharedGroup[1] = 2
	plan.Paths[1].MinRTT, plan.Paths[1].RTT = 10, 40
	if grow() {
		t.Fatal("added a sender while RTT was inflating")
	}
	plan.Paths[1].RTT = 10
	plan.Paths[1].Stalled = true
	if grow() {
		t.Fatal("ignored payload stall")
	}
	plan.Paths[1].Stalled = false
	plan.Paths[1].Delivery = 0
	if grow() {
		t.Fatal("added a socket before delivery confirmation")
	}
	plan.Paths[1].Delivery, plan.Paths[0].Delivery = 1, 1
	if grow() {
		t.Fatal("expanded for low-rate traffic")
	}
	plan.Paths[0].Delivery = 500000
	s.flows.slot(3).since = now
	if grow() {
		t.Fatal("expanded for a burst")
	}
	s.flows.slot(3).since = now.Add(-time.Second)
	s.flows.slot(3).last = now.Add(-time.Second)
	if grow() {
		t.Fatal("expanded for an expired flow")
	}
}

func TestParallelTransfer(t *testing.T) {
	now := time.Unix(500, 0)
	s := Pacer{flows: new(flowTable)}
	plan := Plan{Primary: "tcp6", Paths: []Sample{{Name: "tcp6", Up: true, Delivery: 500000}, {Name: "tcp6#2", Up: true}}}
	for id := uint32(1); id <= 3; id++ {
		f := s.flows.slot(id)
		f.binding = binding{id: id, path: "tcp6", last: now.Add(-time.Duration(id) * time.Millisecond)}
		f.since = now.Add(-time.Second)
	}
	if s.ExpandChannels(plan, "tcp6", 2, now) || s.flows.slot(3).path != "tcp6#2" || s.flows.slot(2).path != "tcp6" {
		t.Fatal("failed to move exactly the longest idle flow")
	}
	plan.Flow = 3
	s.remember(&plan, now, "tcp6")
	if s.stickyPath(&plan, now.Add(time.Millisecond)) != "tcp6#2" {
		t.Fatal("an initial pacing spill cancelled the transfer")
	}
	plan.Paths[1].Stalled = true
	if s.stickyPath(&plan, now.Add(time.Millisecond)) != "tcp6" {
		t.Fatal("trial blocked failover")
	}
}
