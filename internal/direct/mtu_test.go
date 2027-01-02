package direct

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
	"losute/internal/direct/heartbeat"
	"losute/internal/direct/pmtu"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func TestMTULoopback(t *testing.T) {
	a := startNode(t, "", "A", true, ice.NetworkTypeUDP4)
	b := startNode(t, a.Status().Code, "B", true, ice.NetworkTypeUDP4)
	ready := func(from, to testNode) bool {
		v := from.remote(to)
		return len(v.ICE) == 1 && v.ICE[0].PathMTU >= pmtu.EthernetMTU && v.ICE[0].ShardBytes > 1200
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
	m := pmtu.New(false, p.pair.Overhead(), 0)
	path4.sample = route.Sample{Name: "udp4", Up: true, ShardBytes: m.Limit()}
	c := &mtuSocket{maxBytes: pmtu.IPv4MinDatagram}
	link := livePath{room: s, peer: p, path: path4, network: "udp4", conn: c, mtu: m, beats: heartbeat.New(time.Now(), path4.sample)}
	return &link, c
}

func TestMTUPaddedPingLocalRefusal(t *testing.T) {
	link, c := limitedMTULink(t)
	now := time.Now()
	seq := link.beats.Ping(now, true)
	plain := binary.BigEndian.AppendUint64([]byte{wire.Ping}, seq)
	plain = append(plain, make([]byte, wire.ReportSize)...)
	if err := link.writePing(plain, seq, link.mtu.Limit(), now); err != nil {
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
	data := make([]byte, directory.MaxFrameSize)
	data[0] = wire.Sync
	if err := link.writeControl(data); err != nil {
		t.Fatal(err)
	}
	if len(c.frames) < 2 || path4.sample.ShardBytes >= m.Limit() {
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
	if err != nil || frame[0] != wire.MTUProbe || len(frame)+p.pair.Overhead() != pmtu.IPv4MinDatagram {
		t.Fatal("bad probe", err)
	}
	frame[0] = wire.MTUAck
	path4.mtuEpoch.Add(1)
	if err := link.mtuControl(frame[:wire.MTUHeader], now); err != nil {
		t.Fatal(err)
	}
	if path4.ice.PathMTU != 0 || path4.sample.ShardBytes != m.Limit() || link.mtu.Token() != 0 {
		t.Fatal("stale ACK crossed migration")
	}
}
