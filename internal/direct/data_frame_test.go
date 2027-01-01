package direct

import (
	"bytes"
	"math"
	"testing"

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
}
