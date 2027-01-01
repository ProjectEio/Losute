package route

import (
	"testing"
	"time"
)

func TestLiveSelectionFiltersBriefInversions(t *testing.T) {
	var raw, live Selector
	now := time.Unix(1, 0)
	paths := []Sample{{Name: "udp6", Up: true, RTT: 21}, {Name: "udp4", Up: true, RTT: 36}}
	var before, after int
	for i := range 100 {
		paths[0].RTT, paths[1].RTT = 36, 21
		if i%2 == 0 {
			paths[0].RTT, paths[1].RTT = 21, 36
		}
		oldRaw, oldLive := raw.current, live.current
		if raw.Choose(paths, true, true).Primary != oldRaw && i != 0 {
			before++
		}
		if live.ChooseAt(paths, true, true, now).Primary != oldLive && i != 0 {
			after++
		}
		now = now.Add(150 * time.Millisecond)
	}
	t.Logf("alternating RTT, switches %d -> %d", before, after)
	if before != 99 || after != 0 || live.current != "udp6" {
		t.Fatal("noisy paths changed primary")
	}
	if live.ChooseAt(paths, true, true, now).Primary != "udp6" ||
		live.ChooseAt(paths, true, true, now.Add(150*time.Millisecond)).Primary != "udp4" {
		t.Fatal("sustained improvement was ignored")
	}
}

func TestLiveSelectionUrgentFailover(t *testing.T) {
	for _, bad := range []Sample{
		{}, {Up: true, Stalled: true}, {Up: true, RTT: 65}, {Up: true, RTT: 21, Loss: .08}, {Up: true, RTT: 21, Queue: 11},
	} {
		var s Selector
		now := time.Unix(1, 0)
		primary := Sample{Name: "udp4", Up: true, RTT: 20}
		backup := Sample{Name: "udp6", Up: true, RTT: 21}
		s.ChooseAt([]Sample{primary, backup}, true, true, now)
		bad.Name = primary.Name
		if s.ChooseAt([]Sample{bad, backup}, true, true, now.Add(time.Millisecond)).Primary != backup.Name {
			t.Fatalf("deferred urgent failover: %+v", bad)
		}
	}
}
