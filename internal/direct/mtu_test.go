package direct

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// Simulate a link that silently drops every oversized encrypted packet.
func convergeMTU(t *testing.T, m *pathMTU, capacity int, now time.Time) time.Time {
	t.Helper()
	for range 64 {
		n := m.probe(now, interval)
		if n == 0 {
			if m.low != min(capacity, m.maximum()) || m.token != 0 || m.high != m.low {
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
