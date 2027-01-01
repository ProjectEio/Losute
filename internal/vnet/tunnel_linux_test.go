package vnet

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestTunnelHandoffAndCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var peer int
	var assigned [4]byte
	d, err := OpenTunnel(ctx, a, 1500, func(ip [4]byte, mtu int) int {
		if mtu != 1500 {
			t.Fatal("MTU", mtu)
		}
		fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(fds[1]) })
		peer, assigned = fds[1], ip
		return fds[0]
	})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	read := func() <-chan error {
		result := make(chan error, 1)
		go func() {
			var buf [128]byte
			n, err := d.Read(buf[:])
			if err == nil && !bytes.Equal(buf[:n], []byte("in")) {
				err = errors.New("wrong packet")
			}
			result <- err
		}()
		return result
	}
	for _, ip := range [][4]byte{a.IP, b.IP, a.IP} {
		r := read()
		if assigned != ip {
			// Let the reader park in poll on the previous descriptor.
			time.Sleep(10 * time.Millisecond)
			if err := d.SetIP(ip); err != nil {
				t.Fatal(err)
			}
		}
		if assigned != ip {
			t.Fatal("stale VPN address")
		}
		if _, err := unix.Write(peer, []byte("in")); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-r:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("reader not woken on handoff")
		}
		if err := d.Write([]byte("out")); err != nil {
			t.Fatal(err)
		}
		var b [8]byte
		n, _, err := unix.Recvfrom(peer, b[:], unix.MSG_DONTWAIT)
		if err != nil || string(b[:n]) != "out" {
			t.Fatal("write", err)
		}
	}
	idle := read()
	time.Sleep(10 * time.Millisecond)
	cancel()
	select {
	case err := <-idle:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not wake idle VPN")
	}
	if err := d.SetIP(b.IP); !errors.Is(err, context.Canceled) {
		t.Fatal("VPN reopened after cancellation")
	}
}

func TestTunnelFailure(t *testing.T) {
	d, err := OpenTunnel(t.Context(), a, 1500, func([4]byte, int) int { return -1 })
	if d != nil || err == nil {
		t.Fatal("failed VPN authorization accepted")
	}
}
