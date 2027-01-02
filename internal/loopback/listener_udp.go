package loopback

import (
	"context"
	"net"
	"net/netip"
	"sync"
)

// One connected virtual socket per LAN client keeps replies separate even
// when several computers use the same mapped service simultaneously.
type udpClient struct {
	conn     net.Conn
	deadline udpDeadline
}

type udpClients struct {
	mu      sync.Mutex
	active  map[netip.AddrPort]*udpClient
	workers sync.WaitGroup
}

func (l *listener) serveUDP() {
	clients := udpClients{active: make(map[netip.AddrPort]*udpClient)}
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
		client := clients.socket(l, from)
		if client == nil || l.ctx.Err() != nil {
			continue
		}
		client.deadline.renew(client.conn)
		if _, err := client.conn.Write(payload[:n]); err != nil {
			client.conn.Close()
		}
	}
}

func (c *udpClients) socket(l *listener, from netip.AddrPort) *udpClient {
	c.mu.Lock()
	defer c.mu.Unlock()
	if client := c.active[from]; client != nil {
		return client
	}
	if len(c.active) >= maxIncoming || l.ctx.Err() != nil {
		return nil
	}
	remote, err := l.device.Dial(l.ctx, "udp", l.destination)
	if err != nil {
		return nil
	}
	client := &udpClient{conn: remote}
	client.deadline.renew(remote)
	c.active[from] = client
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
			client.deadline.renew(remote)
			n, err := remote.Read(buf)
			if err != nil || l.ctx.Err() != nil || !l.accepts(from.Addr()) {
				return
			}
			if _, err := l.udp.WriteToUDPAddrPort(buf[:n], from); err != nil {
				return
			}
		}
	})
	return client
}
