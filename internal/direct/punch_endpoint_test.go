package direct

import (
	"net"
	"testing"
	"time"

	"losute/internal/traversal"
)

func pairedLoopback(t *testing.T) (*net.UDPConn, traversal.Offer) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ep := conn.LocalAddr().(*net.UDPAddr).AddrPort()
	return conn, traversal.Offer{Addr: ep.Addr(), Port: ep.Port()}
}

func pairedPeer(t *testing.T, s, other *Session) (*peer, *path) {
	t.Helper()
	pair := s.derivePair(other.id, other.private.PublicKey().Bytes(), "local-retry-test")
	if pair == nil {
		t.Fatal("no pair key")
	}
	p := &peer{ctx: s.ctx, pair: pair, PeerView: PeerView{ID: other.id}}
	l := &path{plan: s.plan.Load(), local: offer{Generation: 1}, remote: offer{Generation: 1}, changed: make(notice, 1)}
	return p, l
}

func TestPunchEndpointKeepsVerifiedSocket(t *testing.T) {
	a, b := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	ca, ea := pairedLoopback(t)
	cb, eb := pairedLoopback(t)
	pa, la := pairedPeer(t, a, b)
	pb, lb := pairedPeer(t, b, a)
	result := make(chan punchResult, 1)
	go func() {
		res, _ := a.punchEndpoint(pa, la, 1, ca, eb, []byte("ab"), []byte("ba"), punchEndpointWindow, true)
		result <- res
	}()
	right, ok := b.punchEndpoint(pb, lb, 1, cb, ea, []byte("ba"), []byte("ab"), punchEndpointWindow, true)
	left := <-result
	if !ok || left.conn == nil || right.conn == nil || left.localType != "paired" || right.remoteType != "paired" {
		t.Fatal("paired exchange failed")
	}
	defer left.conn.Close()
	defer right.conn.Close()
	for _, pair := range [][2]*directUDPConn{{left.conn, right.conn}, {right.conn, left.conn}} {
		from, to := pair[0], pair[1]
		if _, err := from.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
		_ = to.conn.SetReadDeadline(time.Now().Add(time.Second))
		var buf [256]byte
		for {
			n, err := to.Read(buf[:])
			if err != nil {
				t.Fatal(err)
			}
			if string(buf[:n]) == "data" {
				break
			}
		}
	}
}

func TestPunchEndpointInterruptedByHandover(t *testing.T) {
	a, b := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	ca, _ := pairedLoopback(t)
	silent, eb := pairedLoopback(t)
	p, l := pairedPeer(t, a, b)
	result := make(chan bool, 1)
	go func() {
		_, ok := a.punchEndpoint(p, l, 1, ca, eb, []byte("ab"), []byte("ba"), 2*time.Second, true)
		result <- ok
	}()
	_ = silent.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	// Even a retransmission must use the observed socket.
	for range 2 {
		_, src, err := silent.ReadFromUDP(buf[:])
		if err != nil {
			t.Fatal(err)
		}
		if src.Port != ca.LocalAddr().(*net.UDPAddr).Port {
			t.Fatal("endpoint changed source port")
		}
	}
	a.installNetwork(a.plan.Load().Snapshot)
	select {
	case ok := <-result:
		if ok {
			t.Fatal("silent target claimed a path")
		}
	case <-time.After(time.Second):
		t.Fatal("retry ignored network cancellation")
	}
	if _, err := ca.WriteTo([]byte("closed"), silent.LocalAddr()); err == nil {
		t.Fatal("lost socket left open")
	}
}
