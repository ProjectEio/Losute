package tcpopen

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetryEndpointVerifiesAndKeepsWinner(t *testing.T) {
	target := localServer(t, func(c net.Conn) error {
		_, err := c.Write([]byte("ready"))
		return err
	})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	var verified atomic.Int32
	conn, err := RetryEndpoint(ctx, target, func(_ context.Context, c *net.TCPConn) error {
		verified.Add(1)
		if addrPortOf(c.RemoteAddr()) != target {
			return errors.New("different endpoint")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var buf [5]byte
	if _, err := io.ReadFull(conn, buf[:]); err != nil || string(buf[:]) != "ready" || verified.Load() != 1 {
		t.Fatalf("winner did not survive cleanup: %q %v, checks=%d", buf, err, verified.Load())
	}
}

func TestRetryEndpointRejectsFailedProof(t *testing.T) {
	target := localServer(t, func(c net.Conn) error {
		var b [1]byte
		_, err := c.Read(b[:])
		if errors.Is(err, io.EOF) {
			return nil
		}
		return err
	})
	fail := errors.New("not our peer")
	var checks atomic.Int32
	c, err := RetryEndpoint(t.Context(), target, func(context.Context, *net.TCPConn) error {
		checks.Add(1)
		return fail
	})
	if c != nil || !errors.Is(err, fail) || checks.Load() != 1 {
		t.Fatalf("connection=%v error=%v checks=%v", c, err, checks.Load())
	}
}

func TestRetryEndpointCancellationAndInputs(t *testing.T) {
	target := netip.MustParseAddrPort("127.0.0.1:35055")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	verify := func(context.Context, *net.TCPConn) error { t.Error("unexpected verification"); return nil }
	if c, err := RetryEndpoint(ctx, target, verify); c != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(c, err)
	}
	if c, err := RetryEndpoint(t.Context(), target, nil); c != nil || err == nil {
		t.Fatal("missing verifier accepted")
	}
	for _, invalid := range []string{"127.0.0.1:80", "[::1]:35055"} {
		if c, err := RetryEndpoint(t.Context(), netip.MustParseAddrPort(invalid), verify); c != nil || err == nil {
			t.Fatal("bad endpoint accepted")
		}
	}
}

func TestRetryEndpointContinuesAfterInterruptedHandshake(t *testing.T) {
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	served := make(chan error, 1)
	go func() {
		for i := 0; i < 2; i++ {
			c, err := ln.AcceptTCP()
			if err != nil {
				served <- err
				return
			}
			if i == 1 {
				_, err = c.Write([]byte("ok"))
			}
			_ = c.Close()
			if err != nil {
				served <- err
				return
			}
		}
		served <- nil
	}()
	peer := ln.Addr().(*net.TCPAddr).AddrPort()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn, err := RetryEndpoint(ctx, peer, func(_ context.Context, c *net.TCPConn) error {
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		var message [2]byte
		if _, err := io.ReadFull(c, message[:]); err != nil {
			return err
		}
		if string(message[:]) != "ok" {
			return errors.New("rejected")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}
