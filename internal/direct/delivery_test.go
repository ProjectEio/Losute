package direct

import (
	"bytes"
	"testing"
	"time"

	"losute/internal/vnet"
	"losute/pkg/route"
)

func TestReceiveOwnedAtBatchRecovery(t *testing.T) {
	invite, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	p := &peer{pair: invite.aead, slot: 2, PeerView: PeerView{ID: "peer"}}
	s := &Session{peers: map[string]*peer{p.ID: p}}
	s.lan.prefix = [4]byte{10, 0, 1, 1}
	s.lan.bySlot[p.slot] = p
	s.lan.device = &roomDevice{ep: vnet.Endpoint{IP: s.lan.prefix}, inject: make(chan injection, 16)}

	var pacer route.Pacer
	now := time.Now()
	plan := route.Plan{
		Primary:   "udp4",
		K:         2,
		M:         2,
		WindowFEC: true,
		Paths: []route.Sample{
			{Name: "udp4", Up: true, RTT: 20, Loss: 0.15, Burst: 3, Rate: 10e6, ShardBytes: 1414},
			{Name: "udp6", Up: true, RTT: 24, Loss: 0.01, Rate: 10e6, ShardBytes: 1414},
		},
	}

	makeApp := func(i int) []byte {
		payload := make([]byte, 120)
		payload[0] = byte(i)
		return append([]byte{appSegment}, udpSegment(payload)...)
	}

	// Send 6 packets, drop seq 3 and seq 4, and collect the emitted WindowFEC repairs.
	var repairs [][]byte
	originals := make([][]byte, 6)
	for i := range 6 {
		seq := uint64(i + 1)
		data := makeApp(i + 1)
		originals[i] = data[1:]
		pkts, err := pacer.Schedule(plan, now.Add(time.Duration(i)*time.Millisecond), seq, data)
		if err != nil {
			t.Fatal(err)
		}
		if seq != 3 && seq != 4 {
			f := rxFrames.Get().(*rxFrame)
			copy(f.buf[:], pkts[0].Frame)
			f.n = len(pkts[0].Frame)
			s.receiveOwnedAt(p, f.buf[:f.n], &f, now)
			releaseRxFrame(f)
		}
		for _, pkt := range pkts[1:] {
			repairs = append(repairs, bytes.Clone(pkt.Frame))
		}
	}
	if len(repairs) < 2 {
		t.Fatalf("expected >=2 WindowFEC repair frames, got %d", len(repairs))
	}
	for _, rep := range repairs {
		f := rxFrames.Get().(*rxFrame)
		copy(f.buf[:], rep)
		f.n = len(rep)
		s.receiveOwnedAt(p, f.buf[:f.n], &f, now)
		releaseRxFrame(f)
	}
	if p.Recovered < 2 || s.lan.view.AdapterDrops != 0 {
		t.Fatalf("expected >=2 recovered frames with 0 drops, got recovered=%d drops=%d", p.Recovered, s.lan.view.AdapterDrops)
	}
	got := make(map[byte]bool)
	for len(s.lan.device.inject) > 0 {
		in := <-s.lan.device.inject
		// Payload byte after the 1-byte protocol and 8-byte UDP header.
		if len(in.packet.Data) > 9 {
			got[in.packet.Data[9]] = true
		}
		in.packet.Release()
		releaseRxFrame(in.raw)
	}
	for i := byte(1); i <= 6; i++ {
		if !got[i] {
			t.Fatalf("missing packet %d after batch WindowFEC recovery: got=%v", i, got)
		}
	}
}
