package route

import (
	"errors"
	"testing"
	"time"
)

func TestStreamFrameBurst(t *testing.T) {
	now := time.Unix(42, 0)
	writers := []Sample{
		{Name: "udp4", Up: true, Rate: InitialRate, ShardBytes: 1200, RTT: 35},
		{Name: "tcp6", Up: true, Rate: InitialRate, ShardBytes: MaxPayload, RTT: 45},
	}
	plan := Plan{Primary: "udp4", Secondary: "tcp6", Paths: writers, Flow: 1, K: 2, M: 1, Duplicate: true}
	var pacer Pacer
	data := make([]byte, MaxPayload)
	// A keyframe arrives in one burst, with two shards per segment.
	// Re-ranking the writers must not move later segments or individual shards.
	for seq := uint64(1); seq <= 32; seq++ {
		p := pacer.StreamPlan(plan, now)
		packets, err := pacer.Schedule(p, now, seq, data)
		if err != nil || len(packets) != 2 {
			t.Fatalf("segment %d: %d packets, %v", seq, len(packets), err)
		}
		for _, pkt := range packets {
			if pkt.Path != "udp4" || !pkt.At.Equal(now) || pkt.Priority || pkt.Deadline != now.Add(MaxQueue) {
				t.Fatal("lost stream ordering or deadline")
			}
		}
		writers[0], writers[1] = writers[1], writers[0]
		plan.Primary, plan.Secondary = writers[0].Name, writers[1].Name
	}
	// A separate TCP connection can still take an idle writer.
	plan.Flow++
	other := pacer.StreamPlan(plan, now)
	if other.Primary != "tcp6" {
		t.Fatal("independent flow was pinned to the busy writer")
	}
	plan.Flow--
	writers[0].Stalled = true
	plan.Paths = writers[1:]
	plan.Primary = writers[1].Name
	if p := pacer.StreamPlan(plan, now); p.Primary != "tcp6" {
		t.Fatal("lost writer prevented failover")
	}
}

func TestStreamBudget(t *testing.T) {
	now := time.Unix(42, 0)
	v := Sample{Name: "udp6", Up: true, Rate: InitialRate, ShardBytes: MaxPayload}
	var controller Controller
	const limit = 16000
	limited := controller.Update(v, Report{}, limit)
	for name, plan := range map[string]Plan{
		"peer limit":   {Primary: v.Name, Paths: []Sample{limited}, Flow: 7, K: 1},
		"shared limit": {Primary: v.Name, Paths: []Sample{v}, Flow: 7, K: 1, Ceiling: limit},
		"draining":     {Primary: v.Name, Paths: []Sample{v}, Flow: 7, K: 1, draining: true},
	} {
		t.Run(name, func(t *testing.T) {
			var pacer Pacer
			p := pacer.StreamPlan(plan, now)
			data := make([]byte, MaxPayload)
			if _, err := pacer.Schedule(p, now, 1, data); err != nil {
				t.Fatal(err)
			}
			if pacer.AdmissionDelay(p, now) <= 0 {
				t.Fatal("stream ignored congestion control")
			}
			if !plan.draining {
				if _, err := pacer.Schedule(p, now, 2, data); !errors.Is(err, ErrBusy) {
					t.Fatal("stream exceeded explicit ceiling", err)
				}
			}
		})
	}
}

func TestStreamEscapesCongestedOrJitteryTCP(t *testing.T) {
	now := time.Unix(100, 0)
	data := make([]byte, 1200)

	// 1. A TCP stream bound to tcp6 escapes to a clean udp6 path once tcp6 builds jitter/queue.
	var pacer Pacer
	tcp := Sample{Name: "tcp6", Up: true, RTT: 40, MinRTT: 30, Jitter: 5, Rate: 4e6, ShardBytes: MaxPayload}
	udp := Sample{Name: "udp6", Up: true, RTT: 25, MinRTT: 20, Jitter: 5, Rate: 4e6, ShardBytes: 1394}
	plan := Plan{Primary: "tcp6", Secondary: "udp6", Paths: []Sample{tcp, udp}, Flow: 99, K: 1}
	p := pacer.StreamPlan(plan, now)
	if _, err := pacer.Schedule(p, now, 1, data); err != nil {
		t.Fatal(err)
	}
	if p.Primary != "tcp6" {
		t.Fatalf("expected initial tcp6 binding, got %s", p.Primary)
	}
	// Degrade tcp6 with queue/jitter while udp6 is clean and lower latency.
	tcp.Queue = 15
	tcp.Jitter = 25
	plan.Paths = []Sample{udp, tcp}
	plan.Primary, plan.Secondary = "udp6", "tcp6"
	p = pacer.StreamPlan(plan, now.Add(50*time.Millisecond))
	if p.Primary != "udp6" {
		t.Fatalf("stream remained stuck on jittery TCP-over-TCP instead of escaping to udp6: got %s", p.Primary)
	}

	// 2. A UDP writer that enters over-budget queueing also triggers escape to an eligible sibling.
	if _, err := pacer.Schedule(p, now.Add(50*time.Millisecond), 2, data); err != nil {
		t.Fatal(err)
	}
	udp.Queue = 40 // >= queueBudgetMS
	udp2 := Sample{Name: "udp4", Up: true, RTT: 28, MinRTT: 22, Jitter: 4, Rate: 4e6, ShardBytes: 1414}
	plan.Paths = []Sample{udp2, udp}
	plan.Primary, plan.Secondary = "udp4", "udp6"
	p = pacer.StreamPlan(plan, now.Add(100*time.Millisecond))
	if p.Primary != "udp4" {
		t.Fatalf("stream stayed on over-budget queued writer: got %s", p.Primary)
	}
}
