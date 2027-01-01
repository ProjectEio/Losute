package direct

import (
	"bytes"
	"math"
	"testing"
	"time"

	"losute/pkg/route"
)

func TestDeliveryReport(t *testing.T) {
	for _, rate := range []float64{0, 102400, float64(math.MaxUint32) + 1} {
		want := route.Report{Delivery: rate, Queue: 2.5, Jitter: 1.1, Burst: 3, Reordered: 7}
		frame := appendReport(nil, want)
		want.Delivery = min(rate, math.MaxUint32)
		if len(frame) != reportSize || decodeReport(frame) != want {
			t.Fatal(rate, frame)
		}
	}
}

func TestPaddedHealthPing(t *testing.T) {
	for _, entries := range []int{0, 1, 2, 24, 253} {
		for _, size := range []int{0, 15, 333, 1150} {
			prefix := make([]byte, 9+reportSize)
			links := make([]byte, 9+route.TableSize(byte(entries)))
			links[8], links[9] = compactFlag, byte(entries)
			ping := padPing(append(prefix, links...), size)
			if !bytes.Equal(pingAnnouncement(ping), links) || len(ping) < dataHeader+size {
				t.Fatal(entries, size)
			}
			if len(pingAnnouncement(ping[:len(prefix)+len(links)-1])) != 0 {
				t.Fatal("truncated table")
			}
		}
	}
	now := time.Now()
	m := measurements{pending: map[uint64]probeFlight{5: {sent: now}}}
	if m.pong(4, now) || !m.pong(5, now) || m.pong(5, now) {
		t.Fatal("unmatched pong")
	}
	if !m.sample.Up || m.sample.RTT <= 0 || m.sample.MinRTT != m.sample.RTT {
		t.Fatal("sub-tick pong interpreted as unmeasured", m.sample)
	}
}

func TestProbeTimeoutAccounting(t *testing.T) {
	for _, padded := range []bool{false, true} {
		now := time.Now()
		m := measurements{last: now, seq: 1, pending: map[uint64]probeFlight{
			1: {sent: now.Add(-2 * time.Second), padded: padded},
		}}
		m.record(true)
		m.ping(now, false)
		if m.pong(1, now) || len(m.pending) != 1 || (m.sample.Loss == 0) != padded {
			t.Fatalf("padded=%v, loss=%v pending=%v", padded, m.sample.Loss, m.pending)
		}
	}
}
