package heartbeat

import (
	"testing"
	"time"

	"losute/pkg/route"
)

func TestPongMatchesExactlyOnce(t *testing.T) {
	now := time.Now()
	m := Window{pending: map[uint64]flight{5: {sent: now}}}
	if m.Pong(4, now) || !m.Pong(5, now) || m.Pong(5, now) {
		t.Fatal("unmatched pong")
	}
	if !m.Sample.Up || m.Sample.RTT <= 0 || m.Sample.MinRTT != m.Sample.RTT {
		t.Fatal("sub-tick pong interpreted as unmeasured", m.Sample)
	}
}

func TestProbeTimeoutAccounting(t *testing.T) {
	for _, padded := range []bool{false, true} {
		now := time.Now()
		m := Window{Last: now, seq: 1, pending: map[uint64]flight{
			1: {sent: now.Add(-2 * time.Second), padded: padded},
		}}
		m.record(true)
		m.Ping(now, false)
		if m.Pong(1, now) || len(m.pending) != 1 || (m.Sample.Loss == 0) != padded {
			t.Fatalf("padded=%v, loss=%v pending=%v", padded, m.Sample.Loss, m.pending)
		}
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
