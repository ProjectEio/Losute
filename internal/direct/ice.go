package direct

import (
	"encoding/binary"
	"errors"
	"io"
	"time"

	"losute/internal/direct/heartbeat"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const (
	interval       = heartbeat.Interval
	pathBatch      = 32
	pacingCoalesce = 250 * time.Microsecond
)

// A live path has one writer. It owns the pacing timer, probe history,
// transport counters and all reusable output buffers for this generation.
type livePath struct {
	room                         *Session
	peer                         *peer
	path                         *path
	conn                         io.ReadWriteCloser
	network                      string
	generation                   int
	tx, rx                       []byte
	sealed, packet               []byte
	beats                        heartbeat.Window
	mtu                          pathMTU
	controlSeq                   uint64
	control                      *route.Decoder
	receiver                     route.Receiver
	controller                   route.Controller
	serial, lastReport, checkSeq uint64
	received                     uint64
	validating                   bool
	validateAfter                time.Time
	period                       time.Duration
}

func (s *Session) transport(p *peer, l *path, c io.ReadWriteCloser, network string, gen int, rtt float64) {
	// ICE has already checked the pair. No additional RTT before first data.
	channel := l.ice.Network
	initial := route.Sample{Name: channel, Up: true, RTT: rtt, MinRTT: rtt, Rate: route.InitialRate}
	mtu := l.mtuFor(c, network, p.pair.Overhead())
	initial.ShardBytes = mtu.limit()
	if network == "tcp4" || network == "tcp6" {
		initial.ShardBytes = route.MaxPayload
	}
	out := make(chan route.Packet, writerSlots)
	s.mu.Lock()
	if p.writable == nil {
		p.writable = make(notice, 1)
	}
	l.out, l.sample, l.updated = out, initial, time.Time{}
	// A new companion must carry a full-size authenticated ping before
	// receiving data. A tiny ICE check alone cannot establish that.
	l.sample.Stalled = channel != network
	l.ice.PathMTU = 0
	p.writable.send()
	s.choose(p)
	s.wake.send()
	s.mu.Unlock()

	epoch := binary.BigEndian.AppendUint64(nil, uint64(gen))
	link := livePath{
		room: s, peer: p, path: l, conn: c, network: network, generation: gen, validating: channel != network,
		tx:    append([]byte("direct:"+s.id+p.ID+channel), epoch...),
		rx:    append([]byte("direct:"+p.ID+s.id+channel), epoch...),
		beats: heartbeat.New(time.Now(), initial),
		mtu:   mtu,
	}
	if udp, ok := c.(*directUDPConn); ok {
		udp.pair = p.pair
		udp.retryBudget.Store(int64(link.beats.Timeout()))
		udp.rebind = portValidation{tx: link.tx, rx: link.rx, migrated: func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if l.out == out {
				l.ice.Migrations++
				l.mtuEpoch.Add(1)
			}
		}}
	}
	link.run(out)
}

func (l *livePath) write(data []byte) error {
	l.sealed = l.peer.pair.Seal(l.sealed[:0], nil, data, l.tx)
	n, err := l.conn.Write(l.sealed)
	if l.mtu.envelope != 0 && (messageTooLarge(err) || err == nil && n != len(l.sealed)) {
		return errDatagramSize
	}
	return err
}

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

func (l *livePath) run(out <-chan route.Packet) {
	done := make(chan struct{})
	defer close(done)
	// Absorb a full writer burst before backpressuring the socket reader.
	incoming := make(chan []byte, writerSlots)
	l.room.workers.Go(func() { l.read(incoming, done) })
	l.period = interval
	tick := time.NewTicker(l.period)
	defer tick.Stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var sendAt <-chan time.Time
	var staged route.Packet
	defer func() { l.retire(out, staged) }()
	readOut := out
	if l.heartbeat(tick) != nil {
		return
	}
	for {
		select {
		case <-l.peer.ctx.Done():
			if l.room.ctx.Err() != nil {
				_ = l.write([]byte{wire.Bye, 1})
			}
			return
		case <-l.path.changed:
			l.room.mu.Lock()
			reset := l.path.remote.Generation > l.generation
			l.room.mu.Unlock()
			if reset {
				return
			}
			continue
		case staged = <-readOut:
		case <-sendAt:
			readOut, sendAt = out, nil
		case <-tick.C:
			if l.heartbeat(tick) != nil || l.expired(time.Now()) {
				return
			}
			continue
		case data, ok := <-incoming:
			if !ok || l.receiveReady(data, incoming, out) != nil {
				return
			}
			continue
		}
		// A timer wake may cover several due frames. Both wake sources
		// drain the same bounded batch, without advancing future frames.
		var err error
		staged, err = l.sendReady(staged, out, incoming)
		if err != nil {
			return
		}
		if staged.Frame != nil {
			readOut = nil
			timer.Reset(time.Until(staged.At))
			sendAt = timer.C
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

// Drain a short batch of already due frames, without waiting for another
// one. Yield to inbound traffic and return any unfinished frame to the
// pacing timer or the retire handler. This generation is the only reader.
func (l *livePath) sendReady(pkt route.Packet, out <-chan route.Packet, incoming <-chan []byte) (route.Packet, error) {
	for sent := 1; ; sent++ {
		backlog := len(out)
		if backlog == writerResume {
			l.peer.writable.send()
		}
		now := time.Now()
		if pkt.At.Sub(now) > pacingCoalesce {
			return pkt, nil
		}
		if err := l.transmit(pkt, now); err != nil {
			return pkt, err
		}
		if sent == pathBatch || backlog == 0 || len(incoming) > 0 {
			return route.Packet{}, nil
		}
		pkt = <-out
	}
}

func (l *livePath) transmit(pkt route.Packet, now time.Time) error {
	if now.After(pkt.Deadline) {
		l.room.mu.Lock()
		l.peer.Dropped++
		l.room.mu.Unlock()
		return nil
	}
	l.syncMTU()
	if l.mtu.envelope != 0 && len(pkt.Frame) > l.mtu.limit()+route.ShardHeader {
		l.moveLarge(pkt, now)
		return nil
	}
	l.packet = binary.BigEndian.AppendUint64(append(l.packet[:0], wire.Data), l.serial+1)
	l.packet = binary.BigEndian.AppendUint64(l.packet, uint64(now.UnixMicro()))
	l.packet = append(l.packet, pkt.Frame...)
	if err := l.write(l.packet); err != nil {
		if errors.Is(err, errDatagramSize) {
			l.reduceMTU(len(l.packet), now)
			l.moveLarge(pkt, now)
			return nil
		}
		return err
	}
	l.serial++
	written := time.Now()
	l.controller.Sent(written, len(pkt.Frame))
	l.beats.Written(written)
	return nil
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
