package direct

import (
	"encoding/binary"
	"errors"
	"io"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

var errDatagramSize = errors.New("UDP datagram did not fit")

func (l *path) mtuFor(conn io.ReadWriteCloser, network string, overhead int) pathMTU {
	if network != "udp4" && network != "udp6" {
		return pathMTU{}
	}
	enabled := l.probeNet != nil && !l.probeNet.disabled.Load()
	if c, ok := conn.(*directUDPConn); ok {
		enabled = enableDF(c.conn, false)
	}
	if !enabled {
		return pathMTU{}
	}
	return newPathMTU(network == "udp6", overhead, l.mtuEpoch.Load())
}

// Only the writer mutates the search. Network and endpoint callbacks
// invalidate its epoch, including any unacknowledged padded datagram.
func (l *livePath) syncMTU() {
	m := &l.mtu
	if m.envelope == 0 {
		return
	}
	if epoch := l.path.mtuEpoch.Load(); epoch != m.epoch {
		*m = newPathMTU(l.network == "udp6", l.peer.pair.Overhead(), epoch)
		l.publishMTU()
	}
}

// Called only on a size change, never for every data write.
func (l *livePath) publishMTU() {
	s := l.room
	s.mu.Lock()
	defer s.mu.Unlock()
	l.path.ice.PathMTU = l.mtu.low
	if size := l.mtu.limit(); size != l.path.sample.ShardBytes {
		l.path.sample.ShardBytes = size
		s.choose(l.peer)
	}
}

func (l *livePath) probeMTU(now time.Time) error {
	m := &l.mtu
	if m.envelope == 0 || !l.beats.Sample.Up || l.beats.Sample.Late {
		return nil
	}
	previous, limit := m.low, m.limit()
	n := m.probe(now, l.beats.Timeout())
	if previous != m.low || limit != m.limit() {
		l.publishMTU()
	}
	if n == 0 {
		return nil
	}
	data := make([]byte, n)
	data[0] = wire.MTUProbe
	binary.BigEndian.PutUint16(data[1:], uint16(n))
	binary.BigEndian.PutUint64(data[3:], m.token)
	if err := l.write(data); err != nil {
		if !errors.Is(err, errDatagramSize) {
			return err
		}
		m.reject(now)
		l.publishMTU()
	}
	return nil
}

func (l *livePath) mtuControl(data []byte, now time.Time) error {
	if len(data) < wire.MTUHeader || l.network != "udp4" && l.network != "udp6" {
		return nil
	}
	length := int(binary.BigEndian.Uint16(data[1:]))
	token := binary.BigEndian.Uint64(data[3:])
	if data[0] == wire.MTUProbe {
		if length != len(data) || token == 0 || length > route.MaxPayload+route.ShardHeader+wire.DataHeader {
			return nil
		}
		data[0] = wire.MTUAck
		return l.write(data[:wire.MTUHeader])
	}
	if len(data) == wire.MTUHeader {
		l.syncMTU()
		if l.mtu.confirm(length, token, now) {
			l.publishMTU()
		}
	}
	return nil
}

// The old frame may have been admitted before a path change. It may move
// only to a currently available writer that can carry the complete shard.
func (l *livePath) moveLarge(pkt route.Packet, now time.Time) {
	l.room.mu.Lock()
	defer l.room.mu.Unlock()
	l.peer.handoff(pkt, now)
}

func (l *livePath) reduceMTU(length int, now time.Time) {
	m := &l.mtu
	if m.envelope != 0 {
		m.shrink(length+m.envelope, now)
		l.publishMTU()
	}
}
