package direct

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"losute/internal/vnet"
	"losute/pkg/fec"
	"losute/pkg/route"
)

// A full-rank set for one window forces all missing sources to become
// available on the same call. Include exact multiples and a partial tail.
func TestReceiveOwnedBatchRecovery(t *testing.T) {
	for _, count := range []int{2, 8, 9, 17, fec.MaxWindowSpan} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			p := &peer{slot: 2, PeerView: PeerView{ID: "peer"}}
			s := &Session{peers: map[string]*peer{p.ID: p}}
			s.lan.prefix = [4]byte{10, 0, 1, 1}
			s.lan.bySlot[p.slot] = p
			q := make(chan injection, count)
			s.lan.device = &roomDevice{ep: vnet.Endpoint{IP: s.lan.prefix}, inject: q}
			seqs := make([]uint64, count)
			packets := make([][]byte, count)
			for i := range count {
				seqs[i] = uint64(i + 1)
				packets[i] = append([]byte{appSegment}, udpSegment(bytes.Repeat([]byte{byte(i + 1)}, 100+i))...)
			}
			for id := 1; id <= count; id++ {
				body := fec.EncodeWindowRepair(byte(id), seqs, packets)
				f := rxFrames.Get().(*rxFrame)
				binary.BigEndian.PutUint64(f.buf[:], uint64(count))
				binary.BigEndian.PutUint16(f.buf[8:], uint16(len(body)-2))
				f.buf[10], f.buf[11], f.buf[12] = 0, byte(count), byte(id)
				f.n = route.ShardHeader + copy(f.buf[route.ShardHeader:], body)
				s.receiveOwned(p, f.buf[:f.n], &f)
				releaseRxFrame(f)
				if id < count && len(q) != 0 {
					t.Fatal("delivered an underdetermined repair")
				}
			}
			if len(q) != count || p.Recovered != count || s.lan.view.AdapterDrops != 0 {
				t.Fatalf("delivered=%d recovered=%d drops=%d", len(q), p.Recovered, s.lan.view.AdapterDrops)
			}
			for i := range count {
				in := <-q
				if !bytes.Equal(in.packet.Data, packets[i][1:]) || (i > 0 && in.raw != nil) {
					t.Fatalf("bad payload, order or lease at %d", i)
				}
				in.packet.Release()
				releaseRxFrame(in.raw)
			}
		})
	}
}

func TestDeliveryUsesSerializedClock(t *testing.T) {
	p := &peer{PeerView: PeerView{ID: "peer"}}
	s := &Session{peers: map[string]*peer{p.ID: p}}
	var pacer route.Pacer
	plan := route.Plan{Primary: "udp4", K: 1, Paths: []route.Sample{{Name: "udp4", Up: true, Rate: 10e6}}}
	data := binary.BigEndian.AppendUint64([]byte{groupDirect}, 1)
	packets, err := pacer.Schedule(plan, time.Now(), 1, append(data, appText, 'a'))
	if err != nil {
		t.Fatal(err)
	}
	// Force decoding to finish before the session is available for delivery.
	s.mu.Lock()
	done := make(chan struct{})
	go func() {
		s.receiveOwned(p, packets[0].Frame, nil)
		close(done)
	}()
	var floor time.Time
	func() {
		defer s.mu.Unlock()
		waitFor(t, func() bool {
			p.decodeMu.Lock()
			defer p.decodeMu.Unlock()
			return p.decoder != nil
		})
		floor = time.Now()
		p.ingress = stormGuard{last: floor, tokens: 1}
	}()
	<-done
	if p.ingress.last.Before(floor) || len(s.messages) != 1 {
		t.Fatal("delivery clock rewound while waiting for the session")
	}
}
