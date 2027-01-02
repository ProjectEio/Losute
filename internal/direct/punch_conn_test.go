package direct

import (
	"bytes"
	"net"
	"net/netip"
	"testing"
	"time"

	"losute/internal/direct/wire"
)

func listenLoopback(tb testing.TB) *net.UDPConn {
	tb.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = conn.Close() })
	return conn
}

func socketAddr(conn *net.UDPConn) netip.AddrPort {
	return conn.LocalAddr().(*net.UDPAddr).AddrPort()
}

type wrappedPacketConn struct {
	net.PacketConn
}

func TestDirectUDPConnRoundtrip(t *testing.T) {
	a, b := listenLoopback(t), listenLoopback(t)
	left := newDirectUDPConn(a, socketAddr(b))
	right := newDirectUDPConn(b, socketAddr(a))
	if left.udp != a || right.udp != b {
		t.Fatal("loopback socket did not take *net.UDPConn fast path")
	}
	if *right.remoteAP.Load() != socketAddr(a) {
		t.Fatal("remoteAP was not initialized")
	}
	payload := []byte("fast-path payload larger than confirm size")
	if _, err := left.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, err := right.Read(buf[:])
	if err != nil || !bytes.Equal(buf[:n], payload) {
		t.Fatalf("fast path roundtrip failed: n=%d err=%v", n, err)
	}
	// Wrapped sockets without a *net.UDPConn fall back to PacketConn.
	fake := newDirectUDPConn(wrappedPacketConn{a}, socketAddr(b))
	if fake.udp != nil {
		t.Fatal("wrapped socket took *net.UDPConn fast path")
	}
	if _, err := fake.Write(payload); err != nil {
		t.Fatal(err)
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	n, err = right.Read(buf[:])
	if err != nil || !bytes.Equal(buf[:n], payload) {
		t.Fatalf("fallback roundtrip failed: n=%d err=%v", n, err)
	}
}

func TestDirectUDPConnExpiredConfirmCleared(t *testing.T) {
	a, b := listenLoopback(t), listenLoopback(t)
	sa, sb := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	pa, _ := pairedPeer(t, sa, sb)
	c := newDirectUDPConn(b, socketAddr(a))
	c.pair = pa.pair
	c.confirmCookie = 42
	c.confirmPacket = []byte("stale confirm")
	c.confirmUntil = time.Now().Add(-time.Second)
	size := 9 + pa.pair.NonceSize() + pa.pair.Overhead()
	packet := make([]byte, size)
	copy(packet, "same-size data")
	if _, err := a.WriteToUDPAddrPort(packet, socketAddr(b)); err != nil {
		t.Fatal(err)
	}
	_ = b.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, err := c.Read(buf[:])
	if err != nil || n != size || !bytes.Equal(buf[:n], packet) {
		t.Fatalf("expired confirm blocked data: n=%d err=%v", n, err)
	}
	if c.confirmPacket != nil {
		t.Fatal("expired confirm packet was not cleared")
	}
	if _, err := a.WriteToUDPAddrPort(packet, socketAddr(b)); err != nil {
		t.Fatal(err)
	}
	n, err = c.Read(buf[:])
	if err != nil || n != size {
		t.Fatalf("cleared confirm broke later data: n=%d err=%v", n, err)
	}
}

func TestDirectUDPConnLiveConfirmAnswered(t *testing.T) {
	a, b := listenLoopback(t), listenLoopback(t)
	sa, sb := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	pa, _ := pairedPeer(t, sa, sb)
	pb, _ := pairedPeer(t, sb, sa)
	rx := []byte("b-a")
	c := newDirectUDPConn(b, socketAddr(a))
	c.pair, c.rxAAD = pa.pair, rx
	c.confirmCookie = 7
	c.confirmPacket = []byte("confirm-reply")
	c.confirmUntil = time.Now().Add(time.Second)
	msg := make([]byte, 9)
	msg[0], msg[8] = punchNominate, 7
	nominate := pb.pair.Seal(nil, nil, msg, rx)
	if _, err := a.WriteToUDPAddrPort(nominate, socketAddr(b)); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	var got string
	go func() {
		var buf [256]byte
		n, err := c.Read(buf[:])
		got = string(buf[:n])
		result <- err
	}()
	_ = a.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, _, err := a.ReadFromUDPAddrPort(buf[:])
	if err != nil || string(buf[:n]) != "confirm-reply" {
		t.Fatalf("confirm response missing: n=%d err=%v", n, err)
	}
	if _, err := a.WriteToUDPAddrPort([]byte("after-confirm"), socketAddr(b)); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil || got != "after-confirm" {
		t.Fatalf("data after confirm failed: %q err=%v", got, err)
	}
}

func TestDirectUDPConnMigrationUpdatesEndpoints(t *testing.T) {
	sa, sb := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	pa, _ := pairedPeer(t, sa, sb)
	pb, _ := pairedPeer(t, sb, sa)
	socket, old, next := listenLoopback(t), listenLoopback(t), listenLoopback(t)
	c := newDirectUDPConn(socket, socketAddr(old))
	tx, rx := []byte("a-b-1"), []byte("b-a-1")
	migrated := 0
	c.pair, c.rebind = pa.pair, portValidation{tx: tx, rx: rx, migrated: func() { migrated++ }}
	_ = socket.SetReadDeadline(time.Now().Add(2 * time.Second))
	result := make(chan error, 1)
	var got string
	go func() {
		var buf [256]byte
		n, err := c.Read(buf[:])
		got = string(buf[:n])
		result <- err
	}()
	plain := make([]byte, 9+wire.ReportSize)
	plain[0] = wire.Ping
	ping := pb.pair.Seal(nil, nil, plain, rx)
	if _, err := next.WriteToUDPAddrPort(ping, socketAddr(socket)); err != nil {
		t.Fatal(err)
	}
	challenge := readProof(t, next, pb, tx)
	challenge[0] = wire.PathResponse
	reply := pb.pair.Seal(nil, nil, challenge, rx)
	if _, err := next.WriteToUDPAddrPort(reply, socketAddr(socket)); err != nil {
		t.Fatal(err)
	}
	if _, err := next.WriteToUDPAddrPort([]byte("after"), socketAddr(socket)); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil || got != "after" || migrated != 1 {
		t.Fatalf("migration failed: got=%q migrated=%d err=%v", got, migrated, err)
	}
	if *c.remoteAP.Load() != socketAddr(next) || c.remoteUA.Load().AddrPort() != socketAddr(next) {
		t.Fatal("verified port did not update both remoteAP and remoteUA")
	}
	if _, err := c.Write([]byte("return")); err != nil {
		t.Fatal(err)
	}
	_ = next.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, src, err := next.ReadFromUDPAddrPort(buf[:])
	if err != nil || string(buf[:n]) != "return" || src != socketAddr(socket) {
		t.Fatalf("writer did not adopt verified port: n=%d src=%v err=%v", n, src, err)
	}
}

func BenchmarkDirectUDPConnReadWrite(b *testing.B) {
	sender, receiver := listenLoopback(b), listenLoopback(b)
	left := newDirectUDPConn(sender, socketAddr(receiver))
	right := newDirectUDPConn(receiver, socketAddr(sender))
	payload := make([]byte, 1200)
	buf := make([]byte, 2048)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := left.Write(payload); err != nil {
			b.Fatal(err)
		}
		n, err := right.Read(buf)
		if err != nil || n != len(payload) {
			b.Fatalf("read n=%d err=%v", n, err)
		}
	}
}

func BenchmarkDirectUDPConnWrite(b *testing.B) {
	sender, receiver := listenLoopback(b), listenLoopback(b)
	peer := newDirectUDPConn(sender, socketAddr(receiver))
	done := make(chan struct{})
	go func() {
		defer close(done)
		var buf [2048]byte
		for {
			if _, _, err := receiver.ReadFromUDPAddrPort(buf[:]); err != nil {
				return
			}
		}
	}()
	b.Cleanup(func() {
		_ = receiver.Close()
		<-done
	})
	payload := make([]byte, 1200)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := peer.Write(payload); err != nil {
			b.Fatal(err)
		}
	}
}
