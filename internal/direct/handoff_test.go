package direct

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct/heartbeat"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func TestWriterHandoffNeedsNoRoundTrip(t *testing.T) {
	var s Session
	s.opts.Networks = []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP6}
	primary := &path{out: make(chan route.Packet, 4), sample: route.Sample{Name: "udp4", Up: true, RTT: 12}}
	backup := &path{out: make(chan route.Packet, 4), sample: route.Sample{Name: "tcp6", Up: true, RTT: 250, Rate: 1000000}}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"udp4": primary, "tcp6": backup}}
	s.choose(p)
	if p.Plan.Primary != "udp4" || p.Plan.Secondary != "" {
		t.Fatal("high RTT backup should remain idle", p.Plan)
	}
	send := func(value byte) {
		t.Helper()
		if err := s.sendDirect(p, []byte{value}, false); err != nil {
			t.Fatal(err)
		}
	}
	send(1)
	staged := <-primary.out
	send(2)
	old := primary.out
	link := livePath{room: &s, peer: p, path: primary, network: "udp4"}
	link.retire(old, staged)
	if p.Plan.Primary != "tcp6" || primary.out != nil || p.Switches != 1 || len(backup.out) != 2 {
		t.Fatal("handoff waited for another network event", p.Plan, len(backup.out))
	}
	send(3)
	if len(backup.out) != 3 {
		t.Fatal("next datagram missed hot standby")
	}
	var decoder route.Decoder
	for want := byte(1); want <= 3; want++ {
		moved := <-backup.out
		data, _ := decoder.Push(moved.Frame)
		if moved.Path != "tcp6" || len(data) != 1 || data[0] != want {
			t.Fatalf("datagram %d got %v", want, data)
		}
	}
	if duplicate, _ := decoder.Push(staged.Frame); duplicate != nil {
		t.Fatal("late primary write was delivered twice")
	}
	primary.out = make(chan route.Packet, 1)
	link.retire(old, staged)
	if primary.out == nil || len(backup.out) != 0 {
		t.Fatal("stale writer retired new generation")
	}
}

func TestFirstPacketAfterIdleUsesBothLiveWriters(t *testing.T) {
	var s Session
	s.opts.Networks = []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP6}
	a := &path{out: make(chan route.Packet, 4), sample: route.Sample{Name: "udp4", Up: true, RTT: 12}}
	b := &path{out: make(chan route.Packet, 4), sample: route.Sample{Name: "tcp6", Up: true, RTT: 15}}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"udp4": a, "tcp6": b}}
	s.choose(p)
	for i := range 2 {
		if err := s.sendDirect(p, []byte{byte(i)}, false); err != nil {
			t.Fatal(err)
		}
	}
	if p.Plan.Duplicate || len(a.out)+len(b.out) != 3 || len(a.out) == 0 || len(b.out) == 0 {
		t.Fatal("expected a one-shot copy on the standby", p.Plan, len(a.out), len(b.out))
	}
	var d route.Decoder
	first, _ := d.Push((<-b.out).Frame)
	copy, _ := d.Push((<-a.out).Frame)
	if len(first) != 1 || first[0] != 0 || copy != nil {
		t.Fatal("standby did not carry the same first packet")
	}
}

func TestHandoffRespectsDeadlineAndWriterCapacity(t *testing.T) {
	now := time.Unix(100, 0)
	out := make(chan route.Packet, 1)
	next := route.Sample{Name: "tcp4", Up: true, Rate: 1000}
	p := peer{paths: map[string]*path{"tcp4": {out: out}}}
	p.Plan.Paths = []route.Sample{next}
	pkt := route.Packet{Frame: []byte{1}, Deadline: now.Add(route.MaxQueue)}
	p.handoff(pkt, now.Add(time.Second))
	p.handoff(pkt, now)
	p.handoff(pkt, now)
	if p.Dropped != 2 || len(out) != 1 {
		t.Fatal("unexpected admission", p.Dropped, len(out))
	}
	<-out
	p.handoff(pkt, now)
	if p.Dropped != 3 || len(out) != 0 {
		t.Fatal("handoff skipped the backup writer's pacing debt")
	}
}

func TestLateHeartbeatProtectsTrafficBeforeTimeout(t *testing.T) {
	var selector route.Selector
	paths := []route.Sample{{Name: "udp4", Up: true, RTT: 20}, {Name: "tcp6", Up: true, RTT: 190}}
	if plan := selector.Choose(paths, true, true); plan.Duplicate {
		t.Fatal("unnecessary warm copy")
	}
	paths[0].Late = true
	plan := selector.Choose(paths, true, true)
	if !plan.Duplicate || plan.Primary != "udp4" || plan.Secondary != "tcp6" {
		t.Fatal("primary must stay active while standby gets a copy", plan)
	}
	var pacer route.Pacer
	packets, err := pacer.Schedule(plan, time.Now(), 1, []byte("data"))
	if err != nil || len(packets) != 2 || packets[0].Path == packets[1].Path {
		t.Fatal("no independent copy", packets, err)
	}
	paths[0].Late = false
	if plan := selector.Choose(paths, true, true); plan.Duplicate {
		t.Fatal("handover protection persisted after recovery")
	}
}

func TestFirstPongResumesIdleWriter(t *testing.T) {
	now := time.Now()
	var s Session
	s.opts.Networks = []ice.NetworkType{ice.NetworkTypeUDP4}
	path4 := &path{out: make(chan route.Packet, 1), sample: route.Sample{Name: "udp4"}}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"udp4": path4}}
	l := livePath{room: &s, peer: p, path: path4, network: "udp4", beats: heartbeat.New(now.Add(-time.Second), path4.sample)}
	seq := l.beats.Ping(now.Add(-20*time.Millisecond), false)
	pong := func(id uint64) { l.pong(binary.BigEndian.AppendUint64([]byte{wire.Pong}, id)) }
	pong(seq + 1)
	if p.Plan.Primary != "" {
		t.Fatal("unmatched reply restored a dead link")
	}
	pong(seq)
	if p.Plan.Primary != "udp4" || !path4.sample.Up || path4.sample.RTT <= 0 {
		t.Fatal("waiting for another control packet after successful recovery", path4.sample)
	}
	if err := s.sendDirect(p, []byte{1}, false); err != nil || len(path4.out) != 1 {
		t.Fatal("first packet after recovery was dropped", err)
	}
}
