package direct

import (
	"encoding/binary"
	"sync"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// rxFrame avoids per-packet heap allocations on the high-rate decrypt path,
// eliminating GC mark-assist jitter at 20+ Mbps. Ownership transfers to
// writeDevice when injected into the virtual adapter, and returns to rxFrames
// immediately after Build or on any non-injected exit path.
type rxFrame struct {
	buf [2048]byte
	n   int
}

var rxFrames = sync.Pool{New: func() any { return new(rxFrame) }}

func releaseRxFrame(f *rxFrame) {
	if f != nil {
		f.n = 0
		rxFrames.Put(f)
	}
}

func (l *livePath) readFrames(incoming chan<- *rxFrame, done <-chan struct{}) {
	defer close(incoming)
	var buf [2048]byte
	for {
		n, err := l.conn.Read(buf[:])
		if err != nil {
			return
		}
		f := rxFrames.Get().(*rxFrame)
		data, err := l.peer.pair.Open(f.buf[:0], nil, buf[:n], l.rx)
		if err != nil || len(data) < 2 {
			releaseRxFrame(f)
			continue
		}
		f.n = len(data)
		select {
		case incoming <- f:
		case <-done:
			releaseRxFrame(f)
			return
		}
	}
}

func (l *livePath) receiveFrames(pkt *rxFrame, incoming <-chan *rxFrame, out <-chan route.Packet) error {
	for n := 1; ; n++ {
		kind := pkt.buf[0]
		err := l.processFrame(pkt.buf[:pkt.n], pkt)
		if err != nil {
			return err
		}
		if n == pathBatch || kind != wire.Data && kind != wire.StreamData || len(incoming) == 0 || len(out) > 0 {
			return l.flushGaps()
		}
		pkt = <-incoming
	}
}

// The writer is the sole reader of incoming. Handle only frames already
// buffered, yielding on control traffic, queued sends or a full batch.
func (l *livePath) receiveReady(data []byte, incoming <-chan []byte, out <-chan route.Packet) error {
	for n := 1; ; n++ {
		if err := l.handle(data); err != nil {
			return err
		}
		if n == pathBatch || data[0] != wire.Data && data[0] != wire.StreamData || len(incoming) == 0 || len(out) > 0 {
			return nil
		}
		data = <-incoming
	}
}

func (l *livePath) handle(data []byte) error {
	return l.handleFrame(data, nil)
}

func (l *livePath) handleFrame(data []byte, owned *rxFrame) error {
	if err := l.processFrame(data, owned); err != nil {
		return err
	}
	return l.flushGaps()
}

func (l *livePath) processFrame(data []byte, owned *rxFrame) error {
	defer func() { releaseRxFrame(owned) }()
	s, p := l.room, l.peer
	if data[0] == wire.ControlShard {
		data = l.readControl(data[1:])
		if data == nil {
			return nil
		}
	}
	switch data[0] {
	case wire.MTUProbe, wire.MTUAck:
		return l.mtuControl(data, time.Now())
	case wire.Ping:
		return l.feedback(data)
	case wire.Pong:
		l.pong(data)
	case wire.PathChallenge:
		if _, ok := l.conn.(*directUDPConn); ok && len(data) == wire.PathProofSize {
			data[0] = wire.PathResponse
			return l.write(data)
		}
	case wire.Sync:
		s.mu.Lock()
		book := s.book
		s.mu.Unlock()
		if book != nil && p.mesh.Receive(book, p.ID, data) {
			return l.write(wire.AckSync(data))
		}
	case wire.Ack:
		if next := p.mesh.Confirm(data, time.Now()); next != nil {
			return l.writeControl(next)
		}
	case wire.Bye:
		// Retire every route through this authenticated peer before another
		// writer can select it, including paths learned from other neighbors.
		var events []peerEvent
		s.mu.Lock()
		if s.book != nil && s.peers[p.ID] == p {
			s.book.Depart(p.ID)
			events = s.reconcile(s.seat, nil, false)
		}
		s.mu.Unlock()
		s.notifyPeers(events)
	case wire.StreamGap:
		return l.answerGap(data, time.Now())
	case wire.StreamRepair:
		l.receiveRepair(data, &owned)
	case wire.Data, wire.StreamData:
		if len(data) <= wire.DataHeader {
			return nil
		}
		frame := data[wire.DataHeader:]
		seq := binary.BigEndian.Uint64(data[1:])
		sent := int64(binary.BigEndian.Uint64(data[9:]))
		l.received++
		now := time.Now()
		l.receiver.Observe(seq, sent, len(frame)+route.Overhead, now)
		if l.orderStream(seq, &owned) {
			return nil
		}
		s.receiveOwned(p, frame, &owned)
	}
	return nil
}
