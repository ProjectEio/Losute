package direct

import (
	"encoding/binary"
	"errors"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func (l *livePath) write(data []byte) error {
	l.sealed = l.peer.pair.Seal(l.sealed[:0], nil, data, l.tx)
	n, err := l.conn.Write(l.sealed)
	if l.mtu.Enabled() && (messageTooLarge(err) || err == nil && n != len(l.sealed)) {
		return errDatagramSize
	}
	return err
}

// Drain a short batch of already due frames, without waiting for another
// one. Yield to inbound traffic and return any unfinished frame to the
// pacing timer or the retire handler. This generation is the only reader.
func (l *livePath) sendReady(pkt route.Packet, out <-chan route.Packet, incoming <-chan *rxFrame) (route.Packet, error) {
	for sent := 1; ; sent++ {
		backlog := len(out)
		l.notifyWritable(backlog + len(l.path.urgent))
		now := time.Now()
		if pkt.At.Sub(now) > pacingCoalesce {
			return pkt, nil
		}
		if err := l.transmit(pkt, now); err != nil {
			return pkt, err
		}
		if sent == pathBatch || backlog == 0 || len(incoming) > 0 || len(l.path.urgent) > 0 {
			return route.Packet{}, nil
		}
		pkt = <-out
	}
}

func (l *livePath) transmit(pkt route.Packet, now time.Time) error {
	// Admission and handoff still use MaxQueue. Once assigned, an ordered
	// segment can survive a writer stall for one feedback period. Dropping
	// the head of a TCP window also blocks every later byte in that window.
	if now.After(pkt.Deadline) && (!pkt.Stream || now.Sub(pkt.Deadline) > interval) {
		l.room.mu.Lock()
		l.peer.Dropped++
		l.room.mu.Unlock()
		return nil
	}
	l.syncMTU()
	if l.mtu.Enabled() && len(pkt.Frame) > l.mtu.Limit()+route.ShardHeader {
		l.moveLarge(pkt, now)
		return nil
	}
	kind := wire.Data
	var streamPorts uint32
	if pkt.Repairable && l.datagram() {
		streamPorts = readSpan(pkt.Frame).ports
		if streamPorts != 0 {
			kind = wire.StreamData
		}
	}
	l.packet = binary.BigEndian.AppendUint64(append(l.packet[:0], kind), l.serial+1)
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
	if kind == wire.StreamData {
		l.rememberStream(pkt.Frame, written)
		l.history.ports = streamPorts
	}
	l.controller.Sent(written, len(pkt.Frame))
	l.beats.Written(written)
	if kind == wire.StreamData {
		return l.probeStreamPorts(streamPorts, written)
	}
	return nil
}

func (l *livePath) notifyWritable(queued int) {
	if queued == writerResume || queued == streamResume {
		l.peer.writable.send()
	}
}
