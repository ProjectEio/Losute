package netsim

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type virtualPacket struct {
	data []byte
	from net.Addr
}

// VirtualConn implements net.PacketConn on top of World + natRouter.
type VirtualConn struct {
	world           *World
	router          *natRouter
	localAddr       *net.UDPAddr
	inbox           chan virtualPacket
	closed          atomic.Bool
	closeCh         chan struct{}
	tcp             *natRouter
	dlMu            sync.Mutex
	readDL, writeDL time.Time
	changed         chan struct{}
}

func newVirtualConn(w *World, r *natRouter, local *net.UDPAddr) *VirtualConn {
	return &VirtualConn{
		world:     w,
		router:    r,
		localAddr: local,
		inbox:     make(chan virtualPacket, 4096),
		closeCh:   make(chan struct{}),
		changed:   make(chan struct{}),
	}
}

func (c *VirtualConn) enqueue(pkt virtualPacket) bool {
	if c.closed.Load() {
		return false
	}
	select {
	case c.inbox <- pkt:
		return true
	default:
		return false
	}
}

func (c *VirtualConn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		if c.closed.Load() {
			return 0, nil, net.ErrClosed
		}
		c.dlMu.Lock()
		dl, changed := c.readDL, c.changed
		c.dlMu.Unlock()
		var timer *time.Timer
		var timeout <-chan time.Time
		if !dl.IsZero() {
			left := time.Until(dl)
			if left <= 0 {
				return 0, nil, os.ErrDeadlineExceeded
			}
			timer = time.NewTimer(left)
			timeout = timer.C
		}
		select {
		case pkt := <-c.inbox:
			if timer != nil {
				timer.Stop()
			}
			return copy(p, pkt.data), pkt.from, nil
		case <-c.closeCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-changed:
			if timer != nil {
				timer.Stop()
			}
		case <-timeout:
			// Recheck in case SetReadDeadline extended the old timer.
		}
	}
}

func (c *VirtualConn) WriteTo(p []byte, addr net.Addr) (int, error) {
	if c.closed.Load() || c.world.closed.Load() {
		return 0, net.ErrClosed
	}
	c.dlMu.Lock()
	dl := c.writeDL
	c.dlMu.Unlock()
	if !dl.IsZero() && !time.Now().Before(dl) {
		return 0, os.ErrDeadlineExceeded
	}
	c.world.sendFromRouter(c.router, p, addr)
	return len(p), nil
}

func (c *VirtualConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		close(c.closeCh)
	}
	return nil
}

func (c *VirtualConn) LocalAddr() net.Addr                { return c.localAddr }
func (c *VirtualConn) SetDeadline(t time.Time) error      { return c.deadline(t, true, true) }
func (c *VirtualConn) SetWriteDeadline(t time.Time) error { return c.deadline(t, false, true) }
func (c *VirtualConn) SetReadDeadline(t time.Time) error  { return c.deadline(t, true, false) }
func (c *VirtualConn) deadline(t time.Time, read, write bool) error {
	c.dlMu.Lock()
	defer c.dlMu.Unlock()
	if c.closed.Load() {
		return net.ErrClosed
	}
	if write {
		c.writeDL = t
	}
	if read && !c.readDL.Equal(t) {
		c.readDL = t
		close(c.changed)
		c.changed = make(chan struct{})
	}
	return nil
}

var _ net.PacketConn = (*VirtualConn)(nil)
