package direct

import (
	"encoding/binary"
	"io"
	"time"

	"losute/internal/direct/heartbeat"
	"losute/internal/direct/pmtu"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const (
	interval       = heartbeat.Interval
	pathBatch      = 16
	pacingCoalesce = 250 * time.Microsecond
)

// A live path has one writer. It owns the pacing timer, probe history,
// transport counters and all reusable output buffers for this generation.
type livePath struct {
	history                      *streamHistory
	order                        streamOrder
	room                         *Session
	peer                         *peer
	path                         *path
	conn                         io.ReadWriteCloser
	network                      string
	generation                   int
	tx, rx                       []byte
	sealed, packet               []byte
	beats                        heartbeat.Window
	mtu                          pmtu.Search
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
	initial.ShardBytes = mtu.Limit()
	if network == "tcp4" || network == "tcp6" {
		initial.ShardBytes = route.MaxPayload
	}
	out := make(chan route.Packet, writerSlots)
	urgent := make(chan route.Packet, writerMargin)
	s.mu.Lock()
	if p.writable == nil {
		p.writable = make(notice, 1)
	}
	l.out, l.urgent, l.sample, l.updated = out, urgent, initial, time.Time{}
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

func (l *livePath) run(out <-chan route.Packet) {
	done := make(chan struct{})
	defer close(done)
	defer l.order.close()
	// Absorb a full writer burst before backpressuring the socket reader.
	incoming := make(chan *rxFrame, writerSlots)
	l.room.workers.Go(func() { l.readFrames(incoming, done) })
	defer func() {
		for {
			select {
			case pkt, ok := <-incoming:
				if !ok {
					return
				}
				releaseRxFrame(pkt)
			default:
				return
			}
		}
	}()
	l.period = interval
	tick := time.NewTicker(l.period)
	defer tick.Stop()
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	var sendAt <-chan time.Time
	var staged, interrupted route.Packet
	defer func() { l.retire(out, interrupted, staged) }()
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
		case pkt := <-l.path.urgent:
			// Keep the pending bulk packet and its timer unchanged. There
			// is still only one owner of encryption, MTU and send counters.
			if l.path.queued() == writerResume {
				l.peer.writable.send()
			}
			if l.transmit(pkt, time.Now()) != nil {
				interrupted = pkt
				return
			}
			continue
		case staged = <-readOut:
		case <-sendAt:
			readOut, sendAt = out, nil
		case <-l.order.timeout:
			l.drainGap(true)
			continue
		case <-tick.C:
			if l.history != nil && time.Now().After(l.history.expires) {
				l.history = nil
			}
			if l.heartbeat(tick) != nil || l.expired(time.Now()) {
				return
			}
			continue
		case pkt, ok := <-incoming:
			if !ok || l.receiveFrames(pkt, incoming, out) != nil {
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
