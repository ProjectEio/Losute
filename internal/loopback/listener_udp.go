package loopback

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

// One connected virtual socket per LAN client keeps replies separate even
// when several computers use the same mapped service simultaneously.
type udpClients struct {
	mu      sync.Mutex
	active  map[netip.AddrPort]net.Conn
	workers sync.WaitGroup
}

func (l *listener) serveUDP() {
	clients := udpClients{active: make(map[netip.AddrPort]net.Conn)}
	defer clients.workers.Wait()
	defer l.ended()
	payload := make([]byte, l.device.mtu-28+1)
	for {
		n, from, err := l.udp.ReadFromUDPAddrPort(payload)
		if err != nil {
			return
		}
		if n == len(payload) || !l.accepts(from.Addr()) {
			continue
		}
		remote := clients.socket(l, from)
		if remote == nil || l.ctx.Err() != nil {
			continue
		}
		_ = remote.SetReadDeadline(time.Now().Add(udpIdle))
		if _, err := remote.Write(payload[:n]); err != nil {
			remote.Close()
		}
	}
}

func (c *udpClients) socket(l *listener, from netip.AddrPort) net.Conn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if conn := c.active[from]; conn != nil {
		return conn
	}
	if len(c.active) >= maxIncoming || l.ctx.Err() != nil {
		return nil
	}
	remote, err := l.device.Dial(l.ctx, "udp", l.destination)
	if err != nil {
		return nil
	}
	c.active[from] = remote
	c.workers.Go(func() {
		defer context.AfterFunc(l.ctx, func() { remote.Close() })()
		defer remote.Close()
		defer func() {
			c.mu.Lock()
			delete(c.active, from)
			c.mu.Unlock()
		}()
		buf := make([]byte, l.device.mtu-28)
		for {
			_ = remote.SetReadDeadline(time.Now().Add(udpIdle))
			n, err := remote.Read(buf)
			if err != nil || l.ctx.Err() != nil || !l.accepts(from.Addr()) {
				return
			}
			if _, err := l.udp.WriteToUDPAddrPort(buf[:n], from); err != nil {
				return
			}
		}
	})
	return remote
}
