package direct

import (
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

// Keep one packet at the source. A large test-side socket buffer would
// dominate the observed delay on a cold connection.
func TestSaturatedLoopback(t *testing.T) {
	if os.Getenv("LOSUTE_FLOW") != "1" {
		t.Skip("set LOSUTE_FLOW=1 to measure local encrypted ICE sessions")
	}
	for _, size := range []int{960, maxUDP} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			d, opts := newEndpoint("sender", ice.NetworkTypeUDP4)
			d.tx = make(chan []byte)
			s, err := Host(t.Context(), opts, tunnel.ProviderLocal)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Close)
			src := testNode{s, d}
			dst := startNode(t, s.Status().Code, "receiver", true, ice.NetworkTypeUDP4)
			waitFor(t, func() bool { return src.remote(dst).Plan.Primary != "" && dst.remote(src).Plan.Primary != "" })
			from, to := src.endpoint(), dst.endpoint()
			segment := udpSegment(make([]byte, size))
			const seconds = 6
			started := time.Now()
			count := make(chan int, 1)
			go func(count chan<- int) {
				end := time.NewTimer(seconds * time.Second)
				defer end.Stop()
				for i := 0; ; i++ {
					binary.BigEndian.PutUint64(segment[9:], uint64(time.Since(started)))
					packet := to.Build(make([]byte, roomMTU), from.IP[3], false, segment)
					select {
					case d.tx <- packet:
					case <-end.C:
						count <- i
						return
					case <-t.Context().Done():
						return
					}
				}
			}(count)
			var times []time.Duration
			var totals [seconds]int
			sent := 0
			for {
				select {
				case sent = <-count:
					count = nil
				case pkt := <-dst.device.rx:
					at := time.Since(started)
					if len(pkt) != 28+size {
						t.Fatal("unexpected packet size", len(pkt))
					}
					created := time.Duration(binary.BigEndian.Uint64(pkt[28:]))
					times = append(times, at-created)
					totals[min(int(at/time.Second), seconds-1)]++
				case <-t.Context().Done():
					return
				}
				if count == nil {
					break
				}
			}
			if len(times) == 0 || sent < len(times) {
				t.Fatal(sent, len(times))
			}
			slices.Sort(times)
			m := src.remote(dst)
			t.Logf("payload=%d offered=%d delivered=%d p50=%v p95=%v p99=%v Mbps=%.2f packets_per_second=%v drops=%d", size, sent, len(times), times[len(times)/2], times[(len(times)*95-1)/100], times[(len(times)*99-1)/100], float64(len(times)*size*8)/(seconds*1e6), totals, m.Dropped)
			t.Logf("feedback %+v", m.Paths)
		})
	}
}
