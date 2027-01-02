package direct

import (
	"encoding/binary"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct/wire"
	"losute/pkg/route"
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
			for count != nil {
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
			}
			if len(times) == 0 || sent < len(times) {
				t.Fatal(sent, len(times))
			}
			// Report the last four seconds separately so faster startup cannot
			// disguise a reduction in sustained throughput.
			const warmup = 2
			steady := 0
			for _, n := range totals[warmup:] {
				steady += n
			}
			m := src.remote(dst)
			txDrops, rxDrops := src.Status().LAN.AdapterDrops, dst.Status().LAN.AdapterDrops
			slices.Sort(times)
			t.Logf("payload=%d offered=%d delivered=%d p50=%v p95=%v p99=%v Mbps=%.2f packets_per_second=%v drops=%d steady_mbps=%.2f tx_adapter_drops=%d rx_adapter_drops=%d", size, sent, len(times), times[len(times)/2], times[(len(times)*95-1)/100], times[(len(times)*99-1)/100], float64(len(times)*size*8)/(seconds*1e6), totals, m.Dropped, float64(steady*size*8)/((seconds-warmup)*1e6), txDrops, rxDrops)
		})
	}
}

func TestReceiveReady(t *testing.T) {
	for _, tc := range []struct {
		name            string
		data, controlAt int
		sending         bool
		want            int
	}{
		{"single", 1, -1, false, 1},
		{"batch limit", pathBatch + 2, -1, false, pathBatch},
		{"writer ready", 4, -1, true, 1},
		{"control interrupts batch", 4, 2, false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &peer{PeerView: PeerView{ID: "sender"}}
			s := &Session{peers: map[string]*peer{p.ID: p}}
			l := livePath{room: s, peer: p}
			incoming := make(chan []byte, tc.data+1)
			out := make(chan route.Packet, 1)
			if tc.sending {
				out <- route.Packet{}
			}
			plan := route.Plan{Primary: "udp4", K: 1, Paths: []route.Sample{{Name: "udp4", Rate: 1e6}}}
			var pace route.Pacer
			for i := range tc.data {
				if tc.controlAt == i {
					incoming <- []byte{wire.Pong, 0}
				}
				seq := uint64(i + 1)
				packets, err := pace.Schedule(plan, time.Now(), seq, append([]byte{appText}, fmt.Sprintf("frame-%d", i)...))
				if err != nil {
					t.Fatal(err)
				}
				data := binary.BigEndian.AppendUint64([]byte{wire.Data}, seq)
				data = binary.BigEndian.AppendUint64(data, uint64(time.Now().UnixMicro()))
				incoming <- append(data, packets[0].Frame...)
			}
			close(incoming)
			if err := l.receiveReady(<-incoming, incoming, out); err != nil {
				t.Fatal(err)
			}
			if len(s.messages) != tc.want || len(incoming) != tc.data-tc.want {
				t.Fatal("unexpected number of deliveries or pending frames", len(s.messages), len(incoming))
			}
			for i, m := range s.messages {
				if m.Text != fmt.Sprintf("frame-%d", i) {
					t.Fatal("reordered batch", i, m.Text)
				}
			}
		})
	}
}
