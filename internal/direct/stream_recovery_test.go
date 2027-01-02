package direct

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"

	"losute/internal/direct/wire"
	"losute/internal/vnet"
	"losute/pkg/route"
)

type streamWire struct {
	io.ReadCloser
	frames [][]byte
}

func (w *streamWire) Write(data []byte) (int, error) {
	w.frames = append(w.frames, bytes.Clone(data))
	return len(data), nil
}

func recoveryPair(t *testing.T) (*livePath, *livePath) {
	t.Helper()
	invite, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	makePath := func() *livePath {
		p := &peer{pair: invite.aead, slot: 1, PeerView: PeerView{ID: "peer"}}
		s := &Session{peers: map[string]*peer{p.ID: p}}
		s.lan.bySlot[p.slot] = p
		s.lan.device = &roomDevice{inject: make(chan injection, historySlots)}
		l := &livePath{peer: p, room: s, network: "udp4", conn: new(streamWire)}
		t.Cleanup(l.order.close)
		return l
	}
	return makePath(), makePath()
}

func sendStreamFrame(t *testing.T, l *livePath, start uint32, port uint16, age time.Duration) {
	t.Helper()
	var pace route.Pacer
	now := time.Now()
	b := make([]byte, 1+1+20+100)
	b[0], b[1], b[14], b[15] = appSegment, 6, 5<<4, 0x10
	binary.BigEndian.PutUint16(b[2:], port)
	binary.BigEndian.PutUint16(b[4:], 443)
	binary.BigEndian.PutUint32(b[6:], start)
	plan := route.Plan{Primary: l.network, Flow: 1, K: 1, Paths: []route.Sample{{Name: l.network, Up: true}}}
	packets, err := pace.Schedule(pace.StreamPlan(plan, now), now, l.serial+1, b)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.transmit(packets[0], now.Add(age)); err != nil {
		t.Fatal(err)
	}
}

func transferStream(t *testing.T, src, dst *livePath, index int) {
	t.Helper()
	f := rxFrames.Get().(*rxFrame)
	data, err := dst.peer.pair.Open(f.buf[:0], nil, src.conn.(*streamWire).frames[index], dst.rx)
	if err != nil {
		t.Fatal(err)
	}
	f.n = len(data)
	if err := dst.handleFrame(data, f); err != nil {
		t.Fatal(err)
	}
}

func expectStream(t *testing.T, l *livePath, starts ...uint32) {
	t.Helper()
	q := l.room.lan.device.inject
	if len(q) != len(starts) || l.room.lan.view.AdapterDrops != 0 {
		t.Fatalf("delivered %d frames, expected %d, drops %d", len(q), len(starts), l.room.lan.view.AdapterDrops)
	}
	for _, want := range starts {
		in := <-q
		start, size := vnet.Segment(in.packet.Data).TCPPayload()
		in.packet.Release()
		releaseRxFrame(in.raw)
		if start != want || size != 100 {
			t.Fatalf("got start %d size %d, want %d size 100", start, size, want)
		}
	}
}

func TestStreamRepairOrder(t *testing.T) {
	a, b := recoveryPair(t)
	for i := range 6 {
		sendStreamFrame(t, a, uint32(i*100), 80, 0)
	}
	for _, i := range []int{0, 3, 5, 3} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 0)
	if len(b.conn.(*streamWire).frames) != 2 {
		t.Fatal("expected one request per gap")
	}
	for _, i := range []int{0, 1, 0} {
		transferStream(t, b, a, i)
	}
	if len(a.conn.(*streamWire).frames) != 9 {
		t.Fatal("duplicate request amplified a repair")
	}
	// The second gap resolves before the first. The missing original
	// then beats its own repair, which must not cause a second delivery.
	for _, i := range []int{8, 7, 1, 6, 2, 4} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 100, 200, 300, 400, 500)
	if b.order.next != 0 || b.order.timeout != nil {
		t.Fatal("resolved gap kept its deadline")
	}
}

func TestStreamGapBounds(t *testing.T) {
	a, b := recoveryPair(t)
	for i, port := range []uint16{80, 80, 80, 443, 443, 443} {
		sendStreamFrame(t, a, uint32(i*100), port, 0)
	}
	for _, i := range []int{0, 2, 3} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 0, 300)
	transferStream(t, a, b, 1)
	expectStream(t, b, 100, 200)
	transferStream(t, a, b, 5)
	expectStream(t, b)
	select {
	case <-b.order.timeout:
		b.drainGap(false)
	case <-time.After(time.Second):
		t.Fatal("unanswered gap held the stream indefinitely")
	}
	expectStream(t, b, 500)
	transferStream(t, b, a, 1)
	transferStream(t, a, b, 6)
	expectStream(t, b)
}

func TestStreamIndependentGapDeadlines(t *testing.T) {
	a, b := recoveryPair(t)
	for i := range 5 {
		sendStreamFrame(t, a, uint32(i*100), 80, 0)
	}
	for _, i := range []int{0, 2, 4} {
		transferStream(t, a, b, i)
	}
	// Expire just the first request. Subsequent data must wait for
	// the second hole without extending the first one's lifetime.
	b.order.pending[2].until = time.Now().Add(-time.Second)
	b.order.pending[4].until = time.Now().Add(interval)
	b.drainGap(false)
	expectStream(t, b, 0, 200)
	if b.order.next != 4 || b.order.timeout == nil {
		t.Fatal("deadline did not advance to the next hole")
	}
	transferStream(t, b, a, 1)
	transferStream(t, a, b, 5)
	expectStream(t, b, 300, 400)
}

func TestStreamGapAcrossTCPWrap(t *testing.T) {
	a, b := recoveryPair(t)
	for _, start := range []uint32{0xffffff9c, 0, 100} {
		sendStreamFrame(t, a, start, 80, 0)
	}
	transferStream(t, a, b, 0)
	transferStream(t, a, b, 2)
	expectStream(t, b, 0xffffff9c)
	transferStream(t, a, b, 1)
	expectStream(t, b, 0, 100)
}

func TestStreamMissingUnrelatedSerial(t *testing.T) {
	for i, name := range []string{"before", "after"} {
		t.Run(name, func(t *testing.T) {
			foreign := i + 1
			a, b := recoveryPair(t)
			sendStreamFrame(t, a, 0, 80, 0)
			for i := 1; i <= 2; i++ {
				if i == foreign {
					sendStreamFrame(t, a, 999, 443, 0)
				} else {
					sendStreamFrame(t, a, 100, 80, 0)
				}
			}
			sendStreamFrame(t, a, 200, 80, 0)
			transferStream(t, a, b, 0)
			transferStream(t, a, b, 3)
			transferStream(t, b, a, 0)
			// The sender can only repair the segment from the requested flow.
			transferStream(t, a, b, 4)
			expectStream(t, b, 0, 100, 200)
			if b.order.next != 0 || b.order.timeout != nil {
				t.Fatal("an unrelated serial still blocks contiguous bytes")
			}
			transferStream(t, a, b, foreign)
			expectStream(t, b, 999)
		})
	}
}

func TestStreamInterleavedRepair(t *testing.T) {
	a, b := recoveryPair(t)
	for i, port := range []uint16{80, 443, 80, 443, 80, 80, 80, 80} {
		sendStreamFrame(t, a, []uint32{0, 0, 100, 100, 200, 300, 400, 500}[i], port, 0)
	}
	for _, i := range []int{0, 5, 7} {
		transferStream(t, a, b, i)
	}
	deadline := b.order.pending[7].until
	transferStream(t, b, a, 0)
	transferStream(t, a, b, 9) // Bytes 200..299 arrive before 100..199.
	expectStream(t, b, 0)
	transferStream(t, a, b, 8)
	expectStream(t, b, 100, 200, 300)
	if b.order.next != 7 || b.order.pending[7].until != deadline {
		t.Fatal("a second hole must retain its original deadline")
	}
	transferStream(t, a, b, 6)
	expectStream(t, b, 400, 500)
}

func TestStreamRetransmissionOverlap(t *testing.T) {
	a, b := recoveryPair(t)
	for _, start := range []uint32{0, 100, 200, 50, 150} {
		sendStreamFrame(t, a, start, 80, 0)
	}
	for _, i := range []int{0, 2, 3} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 0, 50)
	transferStream(t, a, b, 4)
	expectStream(t, b, 150, 200)
}

func TestStreamNativeRetransmissionClosesGap(t *testing.T) {
	a, b := recoveryPair(t)
	for _, start := range []uint32{0xffffff9c, 0, 100, 200, 300, 0, 100, 400} {
		sendStreamFrame(t, a, start, 80, 0)
	}
	for _, i := range []int{0, 3, 4, 5} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 0xffffff9c, 0)
	if b.order.next == 0 {
		t.Fatal("released across an unresolved TCP byte range")
	}
	transferStream(t, a, b, 6)
	transferStream(t, a, b, 7)
	expectStream(t, b, 100, 200, 300, 400)
	transferStream(t, b, a, 0)
	transferStream(t, a, b, 8)
	transferStream(t, a, b, 9)
	expectStream(t, b)
}

func TestStreamHistoryWrap(t *testing.T) {
	a, _ := recoveryPair(t)
	for i := range historySlots + 2 {
		sendStreamFrame(t, a, uint32(100*i), 80, 0)
	}
	req := binary.BigEndian.AppendUint64([]byte{wire.StreamGap}, 1)
	if err := a.answerGap(append(req, 1), time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(a.conn.(*streamWire).frames) != historySlots+2 {
		t.Fatal("expired serial read a later generation of its ring slot")
	}
}

func TestStreamRepairBudget(t *testing.T) {
	a, _ := recoveryPair(t)
	for i := range 4 {
		sendStreamFrame(t, a, uint32(i*100), 80, 0)
	}
	now := time.Now()
	req := binary.BigEndian.AppendUint64([]byte{wire.StreamGap}, 1)
	for _, n := range []byte{0, 4, pathBatch + 1} {
		if err := a.answerGap(append(req, n), now); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.answerGap(append(req, 1), now.Add(recoveryHorizon)); err != nil {
		t.Fatal(err)
	}
	a.history.credit = 0
	if err := a.answerGap(append(req, 1), now); err != nil {
		t.Fatal(err)
	}
	if len(a.conn.(*streamWire).frames) != 4 {
		t.Fatal("invalid, expired or unbudgeted repair sent")
	}
}

func TestStreamWriterExpiry(t *testing.T) {
	a, _ := recoveryPair(t)
	sendStreamFrame(t, a, 0, 80, route.MaxQueue+interval)
	sendStreamFrame(t, a, 100, 80, route.MaxQueue+interval+1)
	now := time.Now()
	if err := a.transmit(route.Packet{Deadline: now.Add(-1)}, now); err != nil {
		t.Fatal(err)
	}
	if a.serial != 1 || a.peer.Dropped != 2 {
		t.Fatal("unexpected writer expiry", a.serial, a.peer.Dropped)
	}
}

func TestStreamLateOtherFlowReleasesGap(t *testing.T) {
	for _, tc := range []struct {
		name string
		port uint16
	}{
		{"other-flow", 443},
		{"pure-ack", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, b := recoveryPair(t)
			sendStreamFrame(t, a, 0, 80, 0)
			if tc.port == 0 {
				ack := make([]byte, 1+1+20)
				ack[0], ack[1], ack[14], ack[15] = appSegment, 6, 5<<4, 0x10
				binary.BigEndian.PutUint16(ack[2:], 80)
				binary.BigEndian.PutUint16(ack[4:], 443)
				var pace route.Pacer
				now := time.Now()
				plan := route.Plan{Primary: a.network, Flow: 1, K: 1, Paths: []route.Sample{{Name: a.network, Up: true}}}
				pkts, err := pace.Schedule(pace.StreamPlan(plan, now), now, a.serial+1, ack)
				if err != nil {
					t.Fatal(err)
				}
				if err := a.transmit(pkts[0], now); err != nil {
					t.Fatal(err)
				}
			} else {
				sendStreamFrame(t, a, 100, tc.port, 0)
			}
			sendStreamFrame(t, a, 200, 80, 0)

			transferStream(t, a, b, 0)
			transferStream(t, a, b, 2)
			expectStream(t, b, 0)
			if b.order.next != 2 || b.order.timeout == nil {
				t.Fatalf("expected held gap at seq 2, got next=%d", b.order.next)
			}
			// Late seq 2 from another flow or a pure ACK closes the gap immediately.
			transferStream(t, a, b, 1)
			q := b.room.lan.device.inject
			if len(q) != 2 {
				t.Fatalf("late non-stream packet left gap stalled: delivered=%d next=%d", len(q), b.order.next)
			}
			first, second := <-q, <-q
			first.packet.Release()
			releaseRxFrame(first.raw)
			start, size := vnet.Segment(second.packet.Data).TCPPayload()
			second.packet.Release()
			releaseRxFrame(second.raw)
			if start != 200 || size != 100 || b.order.next != 0 || b.order.timeout != nil {
				t.Fatalf("unexpected release state: start=%d size=%d next=%d timeout=%v", start, size, b.order.next, b.order.timeout)
			}
		})
	}
}

func TestStreamPureACKPreservesRepairContext(t *testing.T) {
	a, b := recoveryPair(t)
	sendStreamFrame(t, a, 0, 80, 0)
	ack := make([]byte, 1+1+20)
	ack[0], ack[1], ack[14], ack[15] = appSegment, 6, 5<<4, 0x10
	binary.BigEndian.PutUint16(ack[2:], 80)
	binary.BigEndian.PutUint16(ack[4:], 443)
	var pace route.Pacer
	now := time.Now()
	plan := route.Plan{Primary: a.network, Flow: 1, K: 1, Paths: []route.Sample{{Name: a.network, Up: true}}}
	pkts, err := pace.Schedule(pace.StreamPlan(plan, now), now, a.serial+1, ack)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.transmit(pkts[0], now); err != nil {
		t.Fatal(err)
	}
	sendStreamFrame(t, a, 100, 80, 0)
	sendStreamFrame(t, a, 200, 80, 0)

	transferStream(t, a, b, 0)
	transferStream(t, a, b, 1)
	transferStream(t, a, b, 3)
	if len(b.conn.(*streamWire).frames) != 1 {
		t.Fatalf("expected StreamGap after pure ACK, got %d requests", len(b.conn.(*streamWire).frames))
	}
}
