package pmtu

import (
	"testing"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// Simulate a link that silently drops every oversized encrypted packet.
func convergeMTU(t *testing.T, m *Search, capacity int, now time.Time) time.Time {
	t.Helper()
	for range 64 {
		n := m.Probe(now, route.ReportInterval)
		if n == 0 {
			want := min(capacity, m.maximum())
			if capacity >= EthernetMTU && capacity < m.maximum() {
				want = EthernetMTU
			}
			if m.low != want || m.token != 0 || m.high != m.low {
				t.Fatalf("capacity %d: %+v", capacity, m)
			}
			if m.Limit()+route.ShardHeader+wire.DataHeader+m.envelope != m.low {
				t.Fatal("mismatched outer size")
			}
			return now
		}
		if n+m.envelope > capacity {
			now = m.deadline
		} else {
			if !m.Confirm(n, m.token, now) {
				t.Fatal("valid ACK rejected")
			}
			now = now.Add(route.ReportInterval)
		}
	}
	t.Fatal("search failed to converge")
	return now
}

func TestMTUDiscovery(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, capacity := range []int{576, 1100, 1279, 1280, 1361, 1499, 1500, 1501, 9000} {
			m := New(v6, 28, 0)
			if capacity >= m.floor {
				convergeMTU(t, &m, capacity, time.Unix(10, 0))
			}
		}
	}
}

func TestMTURevalidate(t *testing.T) {
	m := New(false, 28, 0)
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
	m := New(false, 28, 0)
	now := time.Unix(20, 0)
	for _, size := range []int{ipv6Floor, EthernetMTU} {
		n := m.Probe(now, route.ReportInterval)
		if n+m.envelope != size || !m.Confirm(n, m.token, now) {
			t.Fatal("unexpected search target", size)
		}
	}
	for range mtuAttempts {
		if m.Probe(now, route.ReportInterval)+m.envelope != m.maximum() {
			t.Fatal("unexpected jumbo target")
		}
		now = m.deadline
	}
	if m.Probe(now, route.ReportInterval) != 0 || m.low != EthernetMTU || m.due.IsZero() {
		t.Fatal("kept probing above Ethernet MTU")
	}
	now = m.due
	n := m.Probe(now, route.ReportInterval)
	if m.token == 0 || !m.Confirm(n, m.token, now) || m.Confirm(n, 0, now) {
		t.Fatal("idle token acknowledged a completed probe")
	}
}

func TestMTUAcks(t *testing.T) {
	now := time.Unix(10, 0)
	m := New(false, 28, 1)
	n := m.Probe(now, route.ReportInterval)
	first := m.token
	if m.Confirm(n+1, first, now) || m.Confirm(n, first+1, now) || m.Confirm(n, first, m.deadline) || m.Probe(now, route.ReportInterval) != 0 {
		t.Fatal("accepted invalid or expired ACK, or sent concurrent probe")
	}
	now = m.deadline
	if m.Probe(now, route.ReportInterval) != n || m.Confirm(n, first, now) || !m.Confirm(n, m.token, now) || m.Confirm(n, first, now) {
		t.Fatal("retry did not isolate outstanding probe")
	}
	n = m.Probe(now, route.ReportInterval)
	first = m.token
	next := New(false, 28, 2)
	if next.Confirm(n, first, now) || next.low != 0 {
		t.Fatal("old path ACK promoted new endpoint")
	}
}
