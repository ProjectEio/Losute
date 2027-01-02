package direct

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"losute/internal/direct/wire"
)

func queuedStream(t *testing.T, src, dst *livePath, i int) *rxFrame {
	t.Helper()
	f := rxFrames.Get().(*rxFrame)
	data, err := dst.peer.pair.Open(f.buf[:0], nil, src.conn.(*streamWire).frames[i], dst.rx)
	if err != nil {
		t.Fatal(err)
	}
	f.n = len(data)
	return f
}

func TestStreamBatchRepair(t *testing.T) {
	for _, missing := range []bool{false, true} {
		a, b := recoveryPair(t)
		for i := range 5 {
			sendStreamFrame(t, a, uint32(100*i), 80, 0)
		}
		transferStream(t, a, b, 0)
		in := make(chan *rxFrame, 3)
		in <- queuedStream(t, a, b, 1)
		in <- queuedStream(t, a, b, 3)
		if !missing {
			in <- queuedStream(t, a, b, 2)
		}
		if err := b.receiveFrames(queuedStream(t, a, b, 4), in, nil); err != nil {
			t.Fatal(err)
		}
		requests := b.conn.(*streamWire).frames
		if missing {
			if len(requests) != 1 {
				t.Fatalf("expected one outstanding packet, got %d requests", len(requests))
			}
			transferStream(t, b, a, 0)
			if got := len(a.conn.(*streamWire).frames); got != 6 {
				t.Fatalf("repaired a queued packet, total frames %d", got)
			}
			transferStream(t, a, b, 5)
		} else if len(requests) != 0 {
			t.Fatal("requested a packet already in the receive batch")
		}
		expectStream(t, b, 0, 100, 200, 300, 400)
	}
}

func reverseACK(next uint32) []byte {
	data := make([]byte, 22)
	data[0], data[1], data[14], data[15] = appSegment, 6, 5<<4, 0x10
	binary.BigEndian.PutUint16(data[2:], 443)
	binary.BigEndian.PutUint16(data[4:], 80)
	binary.BigEndian.PutUint32(data[10:], next)
	return data
}

func TestStreamProgressAcrossWriters(t *testing.T) {
	var progress streamProgress
	at := time.Now()
	const ports = 80<<16 | 443
	progress.observe(reverseACK(0xfffffff0), at)
	progress.observe(reverseACK(42), at)
	progress.observe(reverseACK(20), at.Add(interval))
	if _, ok := progress.peek(ports+pathBatch, at.Add(interval), interval); ok {
		t.Fatal("another port claimed an ACK through a hash collision")
	}
	var claims atomic.Int32
	var writers sync.WaitGroup
	for range pathBatch {
		writers.Go(func() {
			if next, ok := progress.peek(ports, at.Add(interval), interval); ok && progress.claimIf(ports, next, at.Add(interval), interval) {
				claims.Add(1)
				if next != 42 {
					t.Errorf("ACK regressed to %d", next)
				}
			}
		})
	}
	writers.Wait()
	if claims.Load() != 1 {
		t.Fatalf("one cumulative ACK triggered %d writers", claims.Load())
	}
	progress.observe(reverseACK(42), at.Add(interval))
	if _, ok := progress.peek(ports, at.Add(2*interval), interval); ok {
		t.Fatal("duplicate ACK rearmed an already consumed probe")
	}
}

func TestStreamProgressRejectsNonACK(t *testing.T) {
	var progress streamProgress
	at := time.Now()
	for _, flags := range []byte{0, 0x11, 0x12, 0x14} {
		data := reverseACK(120)
		data[15] = flags
		progress.observe(data, at)
	}
	progress.observe(append(reverseACK(120), 0), at)
	progress.observe([]byte{appSegment, 6}, at)
	if _, ok := progress.peek(80<<16|443, at.Add(interval), interval); ok {
		t.Fatal("a non-ACK armed an early repair")
	}
}

func TestStreamProbeBurst(t *testing.T) {
	a, b := recoveryPair(t)
	for i := range 6 {
		sendStreamFrame(t, a, uint32(i*100), 80, 0)
	}
	transferStream(t, a, b, 0)
	h := a.history
	start := time.Now()
	a.beats.Sample.RTT = 40
	for i := 1; i <= 5; i++ {
		h.ring[i].until = start.Add(recoveryHorizon)
	}
	h.ring[6].until = start.Add(recoveryHorizon + time.Millisecond)
	ack := reverseACK(100)
	a.peer.acks.observe(ack, start)
	probe := func(ms int, want int) {
		t.Helper()
		if err := a.probeStream(h.ring[6].frame, start.Add(time.Duration(ms)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if got := len(a.conn.(*streamWire).frames); got != want {
			t.Fatalf("at %d ms got %d frames, want %d", ms, got, want)
		}
	}
	probe(79, 6)
	probe(80, 10)
	a.peer.acks.observe(ack, start.Add(81*time.Millisecond))
	probe(190, 10)
	// The first four packets in a radio burst were lost. Only their
	// replacement reaches the phone before the next original.
	for _, i := range []int{6, 7, 8, 9, 5, 1, 2, 3, 4} {
		transferStream(t, a, b, i)
	}
	expectStream(t, b, 0, 100, 200, 300, 400, 500)
	if b.order.next != 0 || len(b.conn.(*streamWire).frames) != 0 {
		t.Fatal("in-order early repair left a hole")
	}
}

func TestStreamProbeDoesNotJump(t *testing.T) {
	a, b := recoveryPair(t)
	for i := range 4 {
		sendStreamFrame(t, a, uint32(i*100), 80, 0)
	}
	transferStream(t, a, b, 0)
	h := a.history
	now := time.Now()
	if err := a.sendRepair(h.ring[3], now); err != nil {
		t.Fatal(err)
	}
	transferStream(t, a, b, 4)
	expectStream(t, b, 0)
	a.peer.acks.observe(reverseACK(100), now)
	h.credit = repairCredit / 2
	if err := a.probeStream(h.ring[4].frame, now.Add(interval)); err != nil {
		t.Fatal(err)
	}
	if len(a.conn.(*streamWire).frames) != 5 {
		t.Fatal("probe consumed the reserve for requested repairs")
	}
	transferStream(t, a, b, 2)
	transferStream(t, b, a, 0)
	transferStream(t, a, b, 5)
	expectStream(t, b, 100, 200)
}

func TestStreamProbePreservesACKBeforeWait(t *testing.T) {
	a, b := recoveryPair(t)
	start := time.Now()
	a.beats.Sample.RTT = 40
	sendStreamFrame(t, a, 0, 80, 0)
	sendStreamFrame(t, a, 100, 80, 0)
	sendStreamFrame(t, a, 200, 80, 0)
	h := a.history
	h.ring[1].until = start.Add(recoveryHorizon)
	h.ring[2].until = start.Add(16*time.Millisecond + recoveryHorizon)
	h.ring[3].until = start.Add(84*time.Millisecond + recoveryHorizon)
	ports := readSpan(h.ring[1].frame).ports
	a.peer.acks.observe(reverseACK(100), start)
	if err := a.probeStreamPorts(ports, start.Add(84*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 3 {
		t.Fatalf("probed a young unacked frame: %d frames", got)
	}
	if err := a.probeStreamPorts(ports, start.Add(96*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 4 {
		t.Fatalf("lost the armed ACK before the frame aged: %d frames", got)
	}
	f := queuedStream(t, a, b, 3)
	if f.buf[0] != wire.StreamRepair || binary.BigEndian.Uint64(f.buf[1:]) != 2 {
		t.Fatalf("expected repair of frame 1, got kind %d serial %d", f.buf[0], binary.BigEndian.Uint64(f.buf[1:]))
	}
	if err := a.probeStreamPorts(ports, start.Add(190*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 4 {
		t.Fatalf("consumed ACK rearmed the probe: %d frames", got)
	}
}

func TestStreamProbeTailLossViaHeartbeat(t *testing.T) {
	a, b := recoveryPair(t)
	start := time.Now()
	a.beats.Sample.RTT = 40
	sendStreamFrame(t, a, 0, 80, 0)
	sendStreamFrame(t, a, 100, 80, 0)
	h := a.history
	h.ring[1].until = start.Add(recoveryHorizon)
	h.ring[2].until = start.Add(10*time.Millisecond + recoveryHorizon)
	h.ports = readSpan(h.ring[2].frame).ports
	if a.serial != 2 {
		t.Fatalf("expected the tail frame as serial 2, got %d", a.serial)
	}
	a.peer.acks.observe(reverseACK(100), start)
	if err := a.maybeProbeStream(start.Add(70 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 2 {
		t.Fatalf("probed before the wait elapsed: %d frames", got)
	}
	if err := a.maybeProbeStream(start.Add(95 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 3 {
		t.Fatalf("tail loss was not repaired: %d frames", got)
	}
	f := queuedStream(t, a, b, 2)
	if f.buf[0] != wire.StreamRepair || binary.BigEndian.Uint64(f.buf[1:]) != 2 {
		t.Fatalf("expected repair of tail serial 2, got kind %d serial %d", f.buf[0], binary.BigEndian.Uint64(f.buf[1:]))
	}
	if err := a.maybeProbeStream(start.Add(150 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if got := len(a.conn.(*streamWire).frames); got != 3 {
		t.Fatalf("repeated probe resent the tail repair: %d frames", got)
	}
	transferStream(t, a, b, 0)
	transferStream(t, a, b, 2)
	expectStream(t, b, 0, 100)
	if b.order.next != 0 || len(b.conn.(*streamWire).frames) != 0 {
		t.Fatalf("tail repair left a gap: next=%d requests=%d", b.order.next, len(b.conn.(*streamWire).frames))
	}
}
