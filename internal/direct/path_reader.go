package direct

import (
	"encoding/binary"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func (l *livePath) read(incoming chan<- []byte, done <-chan struct{}) {
	defer close(incoming)
	buf := make([]byte, 2048)
	for {
		n, err := l.conn.Read(buf)
		if err != nil {
			return
		}
		// A decrypted packet may outlive this read, including in the
		// reassembly window or virtual adapter queue.
		data, err := l.peer.pair.Open(nil, nil, buf[:n], l.rx)
		if err != nil || len(data) < 2 {
			continue
		}
		select {
		case incoming <- data:
		case <-done:
			return
		}
	}
}

// The writer is the sole reader of incoming. Handle only frames already
// buffered, yielding on control traffic, queued sends or a full batch.
func (l *livePath) receiveReady(data []byte, incoming <-chan []byte, out <-chan route.Packet) error {
	for n := 1; ; n++ {
		if err := l.handle(data); err != nil {
			return err
		}
		if n == pathBatch || data[0] != wire.Data || len(incoming) == 0 || len(out) > 0 {
			return nil
		}
		data = <-incoming
	}
}

func (l *livePath) handle(data []byte) error {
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
		if book != nil && p.mesh.receive(book, p.ID, data) {
			data[0] = wire.Ack
			return l.write(data[:11])
		}
	case wire.Ack:
		if next := p.mesh.confirm(data, time.Now()); next != nil {
			return l.writeControl(next)
		}
	case wire.Bye:
		// Retire every route through this authenticated peer before another
		// writer can select it, including paths learned from other neighbors.
		var events []peerEvent
		s.mu.Lock()
		if s.book != nil && s.peers[p.ID] == p {
			s.book.depart(p.ID)
			events = s.reconcile(s.seat, nil, false)
		}
		s.mu.Unlock()
		s.notifyPeers(events)
	case wire.Data:
		if len(data) <= wire.DataHeader {
			return nil
		}
		frame := data[wire.DataHeader:]
		seq := binary.BigEndian.Uint64(data[1:])
		sent := int64(binary.BigEndian.Uint64(data[9:]))
		l.received++
		l.receiver.Observe(seq, sent, len(frame)+route.Overhead, time.Now())
		s.receive(p, frame)
	}
	return nil
}
