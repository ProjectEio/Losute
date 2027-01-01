package tcpopen

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"losute/pkg/stun"
)

func localServer(t *testing.T, handle func(net.Conn) error) netip.AddrPort {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(4 * time.Second))
		done <- handle(c)
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		if err := <-done; err != nil {
			t.Errorf("test server: %v", err)
		}
	})
	return ln.Addr().(*net.TCPAddr).AddrPort()
}

func bindingResponse(r io.Reader) ([]byte, error) {
	req := make([]byte, stun.HeaderSize)
	if _, err := io.ReadFull(r, req); err != nil {
		return nil, err
	}
	tx, err := stun.ParseBindingRequest(req)
	if err != nil {
		return nil, err
	}
	return stun.BuildBindingResponse(tx, &net.UDPAddr{IP: net.IPv4(192, 0, 2, 1), Port: 45678})
}

func TestBindingReusesSTUNSourceForPeer(t *testing.T) {
	observation := make(chan netip.AddrPort, 1)
	stunAddr := localServer(t, func(c net.Conn) error {
		res, err := bindingResponse(c)
		if err != nil {
			return err
		}
		observation <- c.RemoteAddr().(*net.TCPAddr).AddrPort()
		// A single STUN reply can span multiple reads.
		for _, chunk := range [][]byte{res[:7], res[7:23], res[23:]} {
			if _, err := c.Write(chunk); err != nil {
				return err
			}
		}
		buf := make([]byte, 1)
		if n, err := c.Read(buf); n != 0 || !errors.Is(err, io.EOF) {
			return errors.New("peer traffic leaked to discovery socket")
		}
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b, err := Discover(ctx, stunAddr.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if b.Mapped() != netip.MustParseAddrPort("192.0.2.1:45678") || b.Local() != <-observation {
		t.Fatal("unexpected TCP mapping")
	}
	for _, bad := range []netip.AddrPort{b.Local(), b.Mapped(), stunAddr, {}, netip.MustParseAddrPort("127.0.0.1:80")} {
		if c, err := b.Dial(ctx, bad, nil); err == nil {
			c.Close()
			t.Fatalf("allowed invalid destination %v", bad)
		}
	}
	msg := bytes.Repeat([]byte("data"), 4096)
	to := localServer(t, func(c net.Conn) error {
		if c.RemoteAddr().(*net.TCPAddr).AddrPort() != b.Local() {
			return errors.New("changed source port")
		}
		if _, err := io.CopyN(c, c, int64(len(msg))); err != nil {
			return err
		}
		return nil
	})
	c, err := b.Dial(ctx, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(3 * time.Second))
	if _, err := c.Write(msg); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(msg))
	if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, msg) {
		t.Fatalf("echo mismatch: %v", err)
	}
}

type fakeSTUN struct {
	bytes.Reader
	edit func([]byte) []byte
}

func (f *fakeSTUN) Write(p []byte) (int, error) {
	res, err := bindingResponse(bytes.NewReader(p))
	if err != nil {
		return 0, err
	}
	f.Reset(f.edit(res))
	return len(p), nil
}

func TestBindingRejectsInvalidReplies(t *testing.T) {
	for name, tc := range map[string]struct {
		edit func([]byte) []byte
		want error
	}{
		"transaction":   {func(b []byte) []byte { b[11] ^= 1; return b }, stun.ErrTxMismatch},
		"oversize":      {func(b []byte) []byte { binary.BigEndian.PutUint16(b[2:], 2048); return b[:20] }, stun.ErrNotSTUN},
		"unaligned":     {func(b []byte) []byte { binary.BigEndian.PutUint16(b[2:], 7); return b }, stun.ErrNotSTUN},
		"cookie":        {func(b []byte) []byte { b[4] ^= 1; return b }, stun.ErrNotSTUN},
		"short header":  {func(b []byte) []byte { return b[:12] }, io.ErrUnexpectedEOF},
		"short payload": {func(b []byte) []byte { return b[:26] }, io.ErrUnexpectedEOF},
	} {
		t.Run(name, func(t *testing.T) {
			ep, err := exchange(&fakeSTUN{edit: tc.edit})
			if ep.IsValid() || !errors.Is(err, tc.want) {
				t.Fatalf("got %v %v, want %v", ep, err, tc.want)
			}
		})
	}
}

func TestDiscoveryCancellationClosesSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	addr := localServer(t, func(c net.Conn) error {
		if _, err := bindingResponse(c); err != nil {
			return err
		}
		cancel()
		_, err := c.Read(make([]byte, 1))
		if !errors.Is(err, io.EOF) {
			return errors.New("did not release cancelled socket")
		}
		return nil
	})
	if b, err := Discover(ctx, addr.String(), false); err == nil || b != nil {
		t.Fatal("accepted cancelled discovery")
	}
}

func TestDial6PreservesReleasedCandidate(t *testing.T) {
	loop := &net.TCPAddr{IP: net.IPv6loopback}
	ln, err := net.ListenTCP("tcp6", loop)
	if err != nil {
		t.Skip("IPv6 loopback not available")
	}
	defer ln.Close()
	candidate, err := net.ListenTCP("tcp6", loop)
	if err != nil {
		t.Fatal(err)
	}
	from := candidate.Addr().(*net.TCPAddr).AddrPort()
	_ = candidate.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	c, err := Dial6(ctx, from, ln.Addr().(*net.TCPAddr).AddrPort(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	accepted, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	if accepted.RemoteAddr().(*net.TCPAddr).AddrPort() != from {
		t.Fatal("source TCP6 port changed")
	}
}

func TestDialRetriesRefusedAcrossSkew(t *testing.T) {
	stunAddr := localServer(t, func(c net.Conn) error {
		res, err := bindingResponse(c)
		if err != nil {
			return err
		}
		if _, err := c.Write(res); err != nil {
			return err
		}
		_, _ = c.Read(make([]byte, 1))
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	b, err := Discover(ctx, stunAddr.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// Reserve an ephemeral port, then close it so initial SYNs get refused
	// for longer than the previous 650ms single-retry window.
	tmp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	peerAddr := tmp.Addr().(*net.TCPAddr).AddrPort()
	_ = tmp.Close()

	accepted := make(chan error, 1)
	go func() {
		time.Sleep(950 * time.Millisecond)
		ln, err := net.ListenTCP("tcp4", net.TCPAddrFromAddrPort(peerAddr))
		if err != nil {
			accepted <- err
			return
		}
		defer ln.Close()
		_ = ln.SetDeadline(time.Now().Add(3 * time.Second))
		c, err := ln.Accept()
		if err != nil {
			accepted <- err
			return
		}
		defer c.Close()
		_, err = c.Write([]byte("pong"))
		accepted <- err
	}()

	c, err := b.Dial(ctx, peerAddr, nil)
	if err != nil {
		t.Fatalf("dial across skew failed: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "pong" {
		t.Fatalf("read after delayed open: %q %v", buf, err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
}

func TestDialHybridAcceptsIncomingWhileAnchorOpen(t *testing.T) {
	stunAddr := localServer(t, func(c net.Conn) error {
		res, err := bindingResponse(c)
		if err != nil {
			return err
		}
		if _, err := c.Write(res); err != nil {
			return err
		}
		_, _ = c.Read(make([]byte, 1))
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	b, err := Discover(ctx, stunAddr.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// Pick a closed port on 127.0.0.1 so b.Dial's outbound attempts get refused,
	// forcing the connection to arrive through the concurrent hybrid listener
	// sharing b.Local() with the still-open STUN anchor.
	tmp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	peerTarget := tmp.Addr().(*net.TCPAddr).AddrPort()
	_ = tmp.Close()

	peerErr := make(chan error, 1)
	go func() {
		time.Sleep(180 * time.Millisecond)
		c, err := net.DialTimeout("tcp4", b.Local().String(), 2*time.Second)
		if err != nil {
			peerErr <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("hello")); err != nil {
			peerErr <- err
			return
		}
		buf := make([]byte, 5)
		_, err = io.ReadFull(c, buf)
		if err == nil && string(buf) != "world" {
			err = errors.New("echo mismatch")
		}
		peerErr <- err
	}()

	c, err := b.Dial(ctx, peerTarget, nil)
	if err != nil {
		t.Fatalf("hybrid accept failed: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("incoming read: %q %v", buf, err)
	}
	if _, err := c.Write([]byte("world")); err != nil {
		t.Fatal(err)
	}
	if err := <-peerErr; err != nil {
		t.Fatal(err)
	}
}

func TestDialReturnsRefusedWhenPeerStaysClosed(t *testing.T) {
	stunAddr := localServer(t, func(c net.Conn) error {
		res, err := bindingResponse(c)
		if err != nil {
			return err
		}
		if _, err := c.Write(res); err != nil {
			return err
		}
		_, _ = c.Read(make([]byte, 1))
		return nil
	})
	b, err := Discover(t.Context(), stunAddr.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	tmp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	closedPeer := tmp.Addr().(*net.TCPAddr).AddrPort()
	_ = tmp.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 550*time.Millisecond)
	defer cancel()
	if c, err := b.Dial(ctx, closedPeer, nil); !errors.Is(err, ErrRefused) {
		if c != nil {
			c.Close()
		}
		t.Fatalf("got %v, want ErrRefused", err)
	}
}

func TestDial6StaggeredPeers(t *testing.T) {
	loop := &net.TCPAddr{IP: net.IPv6loopback}
	l1, err := net.ListenTCP("tcp6", loop)
	if err != nil {
		t.Skip("IPv6 loopback not available")
	}
	ep1 := l1.Addr().(*net.TCPAddr).AddrPort()
	_ = l1.Close()
	l2, err := net.ListenTCP("tcp6", loop)
	if err != nil {
		t.Fatal(err)
	}
	ep2 := l2.Addr().(*net.TCPAddr).AddrPort()
	_ = l2.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		time.Sleep(350 * time.Millisecond)
		c, err := Dial6(ctx, ep2, ep1, nil)
		if err != nil {
			errCh <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c.Write([]byte("v6ok")); err != nil {
			errCh <- err
			return
		}
		buf := make([]byte, 4)
		_, err = io.ReadFull(c, buf)
		if err == nil && string(buf) != "ack6" {
			err = errors.New("bad reply")
		}
		errCh <- err
	}()

	c, err := Dial6(ctx, ep1, ep2, nil)
	if err != nil {
		t.Fatalf("Dial6 staggered failed: %v", err)
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "v6ok" {
		t.Fatalf("v6 read: %q %v", buf, err)
	}
	if _, err := c.Write([]byte("ack6")); err != nil {
		t.Fatal(err)
	}
	if err := <-errCh; err != nil {
		t.Fatal(err)
	}
}

func TestScanFindsPeerPortAndVerifies(t *testing.T) {
	stunAddr := localServer(t, func(c net.Conn) error {
		res, err := bindingResponse(c)
		if err != nil {
			return err
		}
		if _, err := c.Write(res); err != nil {
			return err
		}
		_, _ = c.Read(make([]byte, 1))
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	b, err := Discover(ctx, stunAddr.String(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()

	// Decoy listener responds with wrong banner; real peer responds with "OK".
	decoy := localServer(t, func(c net.Conn) error {
		_, _ = c.Write([]byte("NO"))
		return nil
	})
	realPeer := localServer(t, func(c net.Conn) error {
		if c.RemoteAddr().(*net.TCPAddr).AddrPort() != b.Local() {
			return errors.New("scan changed source port")
		}
		if _, err := c.Write([]byte("OK")); err != nil {
			return err
		}
		buf := make([]byte, 2)
		_, err := io.ReadFull(c, buf)
		if err == nil && string(buf) != "HI" {
			return errors.New("bad reply")
		}
		return err
	})

	ports := make([]uint16, 0, 48)
	ports = append(ports, decoy.Port())
	for i := range 30 {
		ports = append(ports, uint16(58000+i))
	}
	ports = append(ports, realPeer.Port())

	verify := func(_ context.Context, c *net.TCPConn) error {
		_ = c.SetDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 2)
		if _, err := io.ReadFull(c, buf); err != nil {
			return err
		}
		if string(buf) != "OK" {
			return errors.New("unexpected peer")
		}
		return c.SetDeadline(time.Time{})
	}

	c, err := b.Scan(ctx, realPeer.Addr(), ports, verify)
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	defer c.Close()
	if _, err := c.Write([]byte("HI")); err != nil {
		t.Fatal(err)
	}
}

func TestSprayAndDialSeqWithVerify(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	// Spray against a Cone listener that only authenticates one socket.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srvErr := make(chan error, 1)
	go func() {
		// Reject first connection to simulate backlog race, accept second.
		if c1, err := ln.Accept(); err == nil {
			_ = c1.Close()
		}
		c2, err := ln.Accept()
		if err != nil {
			srvErr <- err
			return
		}
		defer c2.Close()
		_ = c2.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := c2.Write([]byte("AUTH")); err != nil {
			srvErr <- err
			return
		}
		buf := make([]byte, 4)
		_, err = io.ReadFull(c2, buf)
		if err == nil && string(buf) != "DONE" {
			err = errors.New("bad confirm")
		}
		srvErr <- err
	}()

	verify := func(_ context.Context, c *net.TCPConn) error {
		_ = c.SetDeadline(time.Now().Add(time.Second))
		buf := make([]byte, 4)
		if _, err := io.ReadFull(c, buf); err != nil {
			return err
		}
		if string(buf) != "AUTH" {
			return errors.New("bad auth")
		}
		return c.SetDeadline(time.Time{})
	}

	c, err := Spray(ctx, ln.Addr().(*net.TCPAddr).AddrPort(), 16, verify)
	if err != nil {
		t.Fatalf("Spray failed: %v", err)
	}
	if _, err := c.Write([]byte("DONE")); err != nil {
		c.Close()
		t.Fatal(err)
	}
	_ = c.Close()
	if err := <-srvErr; err != nil {
		t.Fatal(err)
	}

	// DialSeq hits the valid target inside an ordered slice.
	target := localServer(t, func(c net.Conn) error {
		if _, err := c.Write([]byte("AUTH")); err != nil {
			return err
		}
		buf := make([]byte, 4)
		_, err := io.ReadFull(c, buf)
		return err
	})
	targets := []netip.AddrPort{
		netip.MustParseAddrPort("127.0.0.1:59111"),
		netip.MustParseAddrPort("127.0.0.1:59112"),
		target,
		netip.MustParseAddrPort("127.0.0.1:59113"),
	}
	c2, err := DialSeq(ctx, targets, verify)
	if err != nil {
		t.Fatalf("DialSeq failed: %v", err)
	}
	if _, err := c2.Write([]byte("DONE")); err != nil {
		c2.Close()
		t.Fatal(err)
	}
	_ = c2.Close()
}
