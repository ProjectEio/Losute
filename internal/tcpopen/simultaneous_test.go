//go:build usbtest

package tcpopen

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"runtime"
	"testing"
	"time"
)

// This optional OS smoke test uses a loopback STUN fixture. Neither of the
// two peer ports has a listener. Both participants must actively open TCP.
func TestTCPSimultaneousOpen(t *testing.T) {
	if runtime.GOMAXPROCS(0) < 2 {
		t.Skip("simultaneous loopback connects require two schedulable threads")
	}
	// On loopback a SYN can be rejected before the second thread runs.
	// Repeat with a fresh pair to distinguish scheduling from lack of support.
	for range 6 {
		if testOpenPair(t) {
			return
		}
	}
	t.Fatal("OS did not establish a simultaneous loopback TCP connection")
}

func testOpenPair(t *testing.T) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2300*time.Millisecond)
	defer cancel()
	discoverLocal := func() *Binding {
		server := localServer(t, func(c net.Conn) error {
			res, err := bindingResponse(c)
			if err != nil {
				return err
			}
			if _, err = c.Write(res); err != nil {
				return err
			}
			_, err = io.Copy(io.Discard, c)
			return err
		})
		b, err := Discover(ctx, server.String(), false)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	a := discoverLocal()
	defer a.Close()
	b := discoverLocal()
	defer b.Close()
	if !a.Local().Addr().IsLoopback() || !b.Local().Addr().IsLoopback() || a.Local() == b.Local() {
		t.Fatal("expected distinct peer sockets on loopback")
	}
	ready, begin := make(chan struct{}, 2), make(chan struct{})
	result := make(chan *net.TCPConn, 2)
	open := func(src, dst *Binding) {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// Binding.Dial may also accept a connection. Use active sockets
		// exclusively here so an ordinary client/server handshake cannot pass.
		d := net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(src.Local()), Control: reuse}
		target := dst.Local().String()
		ready <- struct{}{}
		<-begin
		c, err := d.DialContext(ctx, "tcp4", target)
		if errors.Is(err, refused) {
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
				c, err = d.DialContext(ctx, "tcp4", target)
			}
		}
		if err != nil {
			t.Logf("loopback open: %v", err)
			result <- nil
			return
		}
		if c.LocalAddr().String() != src.Local().String() || c.RemoteAddr().String() != target {
			_ = c.Close()
			t.Error("active socket changed the requested endpoint pair")
			result <- nil
			return
		}
		result <- c.(*net.TCPConn)
	}
	go open(a, b)
	go open(b, a)
	<-ready
	<-ready
	close(begin)
	x, y := <-result, <-result
	if x != nil {
		defer x.Close()
	}
	if y != nil {
		defer y.Close()
	}
	if x == nil || y == nil {
		return false
	}
	deadline := time.Now().Add(2 * time.Second)
	_ = x.SetDeadline(deadline)
	_ = y.SetDeadline(deadline)
	payload := make([]byte, 16<<10)
	rand.Read(payload)
	echoed := make(chan error, 1)
	go func() {
		_, err := io.CopyN(y, y, int64(len(payload)))
		echoed <- err
	}()
	if _, err := x.Write(payload); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, len(payload))
	if _, err := io.ReadFull(x, reply); err != nil {
		t.Fatal(err)
	}
	if err := <-echoed; err != nil || !bytes.Equal(payload, reply) {
		t.Fatalf("bad echo: %v", err)
	}
	return true
}
