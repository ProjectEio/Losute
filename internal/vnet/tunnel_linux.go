package vnet

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	"golang.org/x/sys/unix"
)

// Android VpnService transfers ownership of a non-blocking TUN fd to us.
// eventfd wakes an idle reader for both cancellation and address handoff.
type tunnel struct {
	ctx       context.Context
	establish func([4]byte, int) int
	mtu       int
	mu        sync.RWMutex
	fd, event int
	stop      func() bool
}

func OpenTunnel(ctx context.Context, ep Endpoint, mtu int, establish func([4]byte, int) int) (Device, error) {
	event, err := unix.Eventfd(0, unix.EFD_NONBLOCK|unix.EFD_CLOEXEC)
	if err != nil {
		return nil, err
	}
	d := &tunnel{ctx: ctx, establish: establish, mtu: mtu, fd: -1, event: event}
	d.stop = context.AfterFunc(ctx, func() { d.mu.Lock(); defer d.mu.Unlock(); d.wake() })
	if err := d.SetIP(ep.IP); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *tunnel) wake() {
	if d.event >= 0 {
		var b [8]byte
		binary.NativeEndian.PutUint64(b[:], 1)
		for {
			if _, err := unix.Write(d.event, b[:]); err != unix.EINTR {
				return
			}
		}
	}
}

func (d *tunnel) SetIP(ip [4]byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.event < 0 || d.ctx.Err() != nil {
		return context.Canceled
	}
	fd := d.establish(ip, d.mtu)
	if fd < 0 {
		return errors.New("网络隧道启动失败，请检查系统授权")
	}
	if err := unix.SetNonblock(fd, true); err != nil {
		_ = unix.Close(fd)
		return err
	}
	old := d.fd
	d.fd = fd
	if old >= 0 {
		d.wake()
		_ = unix.Close(old)
	}
	return nil
}

func (d *tunnel) Read(b []byte) (int, error) {
	for d.ctx.Err() == nil {
		d.mu.RLock()
		fd, event := d.fd, d.event
		d.mu.RUnlock()
		if fd < 0 {
			return 0, io.ErrClosedPipe
		}
		p := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}, {Fd: int32(event), Events: unix.POLLIN}}
		if _, err := unix.Poll(p, -1); err != nil {
			if err == unix.EINTR {
				continue
			}
			return 0, err
		}
		d.mu.RLock()
		if p[1].Revents != 0 || d.fd != fd {
			var drain [8]byte
			_, _ = unix.Read(d.event, drain[:])
			d.mu.RUnlock()
			continue
		}
		n, err := unix.Read(fd, b)
		d.mu.RUnlock()
		if err == unix.EINTR || err == unix.EAGAIN {
			continue
		}
		if n == 0 && err == nil {
			return 0, io.EOF
		}
		return n, err
	}
	return 0, d.ctx.Err()
}

func (d *tunnel) Write(b []byte) error {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.fd < 0 {
		return io.ErrClosedPipe
	}
	n, err := unix.Write(d.fd, b)
	if err == nil && n != len(b) {
		return io.ErrShortWrite
	}
	return err
}

// Called by the room after the two packet pumps have stopped.
func (d *tunnel) Close() {
	d.stop()
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.fd >= 0 {
		_ = unix.Close(d.fd)
		d.fd = -1
	}
	if d.event >= 0 {
		_ = unix.Close(d.event)
		d.event = -1
	}
}
