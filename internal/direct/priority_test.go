package direct

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/route"
)

func TestParallelWriterPriority(t *testing.T) {
	for _, n := range []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4} {
		t.Run(n.String(), func(t *testing.T) {
			a := startNode(t, "", "sender", true, n)
			b := startNode(t, a.Status().Code, "receiver", true, n)
			waitFor(t, func() bool { return a.remote(b).Plan.Primary == n.String() && b.remote(a).Plan.Primary == n.String() })
			a.mu.Lock()
			l := a.peers[b.id].paths[n.String()]
			a.mu.Unlock()
			plan := route.Plan{Primary: n.String(), K: 1, Flow: 1, Paths: []route.Sample{{Name: n.String(), Up: true, Rate: 1e6}}}
			var pacer route.Pacer
			input := []byte("input")
			blob := bytes.Repeat([]byte("b"), 1000)
			wantInput := a.datagram(b, false, input)
			wantBulk := a.datagram(b, false, blob)
			now := time.Now()
			bulk, err := pacer.Schedule(plan, now, 1, append([]byte{appSegment}, udpSegment(blob)...))
			if err != nil {
				t.Fatal(err)
			}
			plan.Flow = 2
			small, err := pacer.Schedule(plan, now, 2, append([]byte{appSegment}, udpSegment(input)...))
			if err != nil || !small[0].Priority {
				t.Fatal("missing priority reservation", err)
			}
			// Widen the artificial wait so even a slow CI host can distinguish
			// preemption from accidentally waking the regular timer early.
			bulk[0].At = now.Add(300 * time.Millisecond)
			bulk[0].Deadline = now.Add(2 * time.Second)
			small[0].Deadline = bulk[0].Deadline
			a.mu.Lock()
			l.enqueue(bulk[0])
			a.mu.Unlock()
			waitFor(t, func() bool {
				a.mu.Lock()
				defer a.mu.Unlock()
				return l.queued() == 0
			})
			start := time.Now()
			a.mu.Lock()
			l.enqueue(small[0])
			a.mu.Unlock()
			b.expect(t, wantInput)
			if !time.Now().Before(bulk[0].At) {
				t.Fatal("interactive packet waited for the bulk timer")
			}
			t.Logf("priority delivery %v", time.Since(start))
			b.expect(t, wantBulk)
			if time.Now().Before(bulk[0].At.Add(-pacingCoalesce)) {
				t.Fatal("bulk frame was released early")
			}
		})
	}
}

func TestPrioritySharesWriterSlots(t *testing.T) {
	l := &path{out: make(chan route.Packet, 4), urgent: make(chan route.Packet, 2)}
	p := peer{paths: map[string]*path{"udp4": l}}
	for i := range 4 {
		if p.freeSlots("udp4") != 4-i {
			t.Fatal("priority exceeded the shared queue budget")
		}
		l.enqueue(route.Packet{Priority: true})
	}
	if p.freeSlots("udp4") != 0 || len(l.urgent) != 2 || len(l.out) != 2 {
		t.Fatal("unexpected writer occupancy")
	}
}
