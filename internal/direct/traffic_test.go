package direct

import (
	"testing"
	"time"

	"losute/pkg/route"
)

func TestPressureTracksActiveSenders(t *testing.T) {
	now := time.Unix(100, 0)
	s := fullRoom(now)
	for _, p := range s.peers {
		p.paths = map[string]*path{"udp4": {updated: now, sample: route.Sample{Up: true, Delivery: 5000, Queue: 20}}}
	}
	a, b := s.lan.bySlot[1], s.lan.bySlot[2]
	a.lastSend, b.lastSend = now, now.Add(-idleAfter)
	s.refreshPressure(now)
	if s.guard.Active(now) {
		t.Fatal("an idle sender triggered uplink protection")
	}
	now = now.Add(25 * time.Millisecond)
	b.lastSend = now
	s.refreshPressure(now)
	if !s.guard.Active(now) {
		t.Fatal("shared queue pressure went undetected")
	}
	now = now.Add(idleAfter + time.Second)
	s.refreshPressure(now)
	if s.guard.Active(now) {
		t.Fatal("old measurements kept idle senders throttled")
	}
}

func BenchmarkPressure254(b *testing.B) {
	now := time.Now()
	s := fullRoom(now)
	for _, p := range s.peers {
		p.lastSend = now
		p.paths = map[string]*path{"udp4": {updated: now, sample: route.Sample{Up: true, Delivery: 5000}}}
	}
	b.ReportAllocs()
	for b.Loop() {
		s.lastPressure = time.Time{}
		s.refreshPressure(now)
	}
}
