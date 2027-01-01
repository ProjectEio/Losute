package direct

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct/heartbeat"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// Simulate a link that silently drops every oversized encrypted packet.
func convergeMTU(t *testing.T, m *pathMTU, capacity int, now time.Time) time.Time {
	t.Helper()
	for range 64 {
		n := m.probe(now, interval)
		if n == 0 {
			want := min(capacity, m.maximum())
			if capacity >= ethernetMTU && capacity < m.maximum() {
				want = ethernetMTU
			}
			if m.low != want || m.token != 0 || m.high != m.low {
				t.Fatalf("capacity %d: %+v", capacity, m)
			}
			if m.limit()+route.ShardHeader+wire.DataHeader+m.envelope != m.low {
				t.Fatal("mismatched outer size")
			}
			return now
		}
		if n+m.envelope > capacity {
			now = m.deadline
		} else {
			if !m.confirm(n, m.token, now) {
				t.Fatal("valid ACK rejected")
			}
			now = now.Add(interval)
		}
	}
	t.Fatal("search failed to converge")
	return now
}

func TestMTUDiscovery(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, capacity := range []int{576, 1100, 1279, 1280, 1361, 1499, 1500, 1501, 9000} {
			m := newPathMTU(v6, 28, 0)
			if capacity >= m.floor {
				convergeMTU(t, &m, capacity, time.Unix(10, 0))
			}
		}
	}
}

func TestMTURevalidate(t *testing.T) {
	m := newPathMTU(false, 28, 0)
	convergeMTU(t, &m, 1500, time.Unix(10, 0))
	convergeMTU(t, &m, 1100, m.due)
	convergeMTU(t, &m, 1500, m.raise)
	m.shrink(1300, m.due)
	if m.low != 0 || m.target != ipv4Floor || m.high != 1299 {
		t.Fatalf("local size error: %+v", m)
	}
	convergeMTU(t, &m, 1242, time.Unix(1200, 0))
}

func TestMTUEthernetStopsAfterFullFrame(t *testing.T) {
	m := newPathMTU(false, 28, 0)
	now := time.Unix(20, 0)
	for _, size := range []int{ipv6Floor, ethernetMTU} {
		n := m.probe(now, interval)
		if n+m.envelope != size || !m.confirm(n, m.token, now) {
			t.Fatal("unexpected search target", size)
		}
	}
	for range mtuAttempts {
		if m.probe(now, interval)+m.envelope != m.maximum() {
			t.Fatal("unexpected jumbo target")
		}
		now = m.deadline
	}
	if m.probe(now, interval) != 0 || m.low != ethernetMTU || m.due.IsZero() {
		t.Fatal("kept probing above Ethernet MTU")
	}
	now = m.due
	n := m.probe(now, interval)
	if m.token == 0 || !m.confirm(n, m.token, now) || m.confirm(n, 0, now) {
		t.Fatal("idle token acknowledged a completed probe")
	}
}

func TestMTUAcks(t *testing.T) {
	now := time.Unix(10, 0)
	m := newPathMTU(false, 28, 1)
	n := m.probe(now, interval)
	first := m.token
	if m.confirm(n+1, first, now) || m.confirm(n, first+1, now) || m.confirm(n, first, m.deadline) || m.probe(now, interval) != 0 {
		t.Fatal("accepted invalid or expired ACK, or sent concurrent probe")
	}
	now = m.deadline
	if m.probe(now, interval) != n || m.confirm(n, first, now) || !m.confirm(n, m.token, now) || m.confirm(n, first, now) {
		t.Fatal("retry did not isolate outstanding probe")
	}
	n = m.probe(now, interval)
	first = m.token
	next := newPathMTU(false, 28, 2)
	if next.confirm(n, first, now) || next.low != 0 {
		t.Fatal("old path ACK promoted new endpoint")
	}
}

func TestMTULoopback(t *testing.T) {
	a := startNode(t, "", "A", true, ice.NetworkTypeUDP4)
	b := startNode(t, a.Status().Code, "B", true, ice.NetworkTypeUDP4)
	ready := func(from, to testNode) bool {
		v := from.remote(to)
		return len(v.ICE) == 1 && v.ICE[0].PathMTU >= ethernetMTU && v.ICE[0].ShardBytes > 1200
	}
	waitFor(t, func() bool { return ready(a, b) && ready(b, a) })
	t.Logf("A %+v B %+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
	checkDatagram(t, a, b, bytes.Repeat([]byte{1}, 1200))
	checkDatagram(t, b, a, bytes.Repeat([]byte{2}, roomMTU-28))
}

// Match the ICE transport's short write when the socket refuses a datagram.
type mtuSocket struct {
	bytes.Reader
	maxBytes int
	frames   [][]byte
}

func (c *mtuSocket) Write(payload []byte) (int, error) {
	if len(payload) > c.maxBytes {
		return 0, nil
	}
	c.frames = append(c.frames, bytes.Clone(payload))
	return len(payload), nil
}

func (c *mtuSocket) Close() error { return nil }

func limitedMTULink(t *testing.T) (*livePath, *mtuSocket) {
	t.Helper()
	opts := Options{Name: "a", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	s := testSession(t, opts)
	opts.Name = "b"
	other := testSession(t, opts)
	p, path4 := pairedPeer(t, s, other)
	p.paths = map[string]*path{"udp4": path4}
	m := newPathMTU(false, p.pair.Overhead(), 0)
	path4.sample = route.Sample{Name: "udp4", Up: true, ShardBytes: m.limit()}
	c := &mtuSocket{maxBytes: ipv4Floor - ipv4Header - udpHeader}
	link := livePath{room: s, peer: p, path: path4, network: "udp4", conn: c, mtu: m, beats: heartbeat.New(time.Now(), path4.sample)}
	return &link, c
}

func TestMTUPaddedPingLocalRefusal(t *testing.T) {
	link, c := limitedMTULink(t)
	now := time.Now()
	seq := link.beats.Ping(now, true)
	plain := binary.BigEndian.AppendUint64([]byte{wire.Ping}, seq)
	plain = append(plain, make([]byte, wire.ReportSize)...)
	if err := link.writePing(plain, seq, link.mtu.limit(), now); err != nil {
		t.Fatal(err)
	}
	if len(c.frames) != 1 || link.checkSeq != 0 {
		t.Fatal("missed heartbeat or armed payload recovery")
	}
	got, err := link.peer.pair.Open(nil, nil, c.frames[0], nil)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatal("ordinary heartbeat did not keep its original report and sequence")
	}
	link.beats.Ping(now.Add(2*time.Second), false)
	if link.beats.Sample.Loss == 0 {
		t.Fatal("ordinary ping still marked as padded")
	}
}

func TestMTUShortWriteAndMigration(t *testing.T) {
	link, c := limitedMTULink(t)
	p, path4, m := link.peer, link.path, link.mtu
	data := make([]byte, meshChunk+13)
	data[0] = wire.Sync
	if err := link.writeControl(data); err != nil {
		t.Fatal(err)
	}
	if len(c.frames) < 2 || path4.sample.ShardBytes >= m.limit() {
		t.Fatal("oversized control frame did not shrink and retry")
	}
	slices.Reverse(c.frames)
	var reconstructed []byte
	for _, raw := range c.frames {
		frame, err := p.pair.Open(nil, nil, raw, nil)
		if err != nil || frame[0] != wire.ControlShard {
			t.Fatal("invalid sealed shard", err)
		}
		reconstructed = link.readControl(frame[1:])
	}
	if !bytes.Equal(data, reconstructed) {
		t.Fatal("failed to reassemble narrow-path control traffic")
	}
	now := time.Now()
	if err := link.probeMTU(now); err != nil {
		t.Fatal(err)
	}
	frame, err := p.pair.Open(nil, nil, c.frames[len(c.frames)-1], nil)
	if err != nil || frame[0] != wire.MTUProbe || len(frame)+m.envelope != ipv4Floor {
		t.Fatal("bad probe", err)
	}
	frame[0] = wire.MTUAck
	path4.mtuEpoch.Add(1)
	if err := link.mtuControl(frame[:wire.MTUHeader], now); err != nil {
		t.Fatal(err)
	}
	if path4.ice.PathMTU != 0 || path4.sample.ShardBytes != m.limit() || link.mtu.token != 0 {
		t.Fatal("stale ACK crossed migration")
	}
}
