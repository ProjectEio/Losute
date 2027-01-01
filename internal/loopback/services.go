package loopback

import (
	"context"
	"io"
	"net"
	"strconv"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

// Use the virtual stack's unmatched-packet handlers. No host port range
// is opened or scanned. A member reaching our private IP and port P is
// connected only to 127.0.0.1:P, for the lifetime of this flow.
const maxIncoming = 512
const udpIdle = 90 * time.Second

type incoming struct {
	ctx    context.Context
	cancel context.CancelFunc
	slot   byte
}

func (d *Device) forwardServices() {
	t := tcp.NewForwarder(d.net, 0, 128, d.acceptTCP)
	u := udp.NewForwarder(d.net, d.acceptUDP)
	d.net.SetTransportProtocolHandler(tcp.ProtocolNumber, t.HandlePacket)
	d.net.SetTransportProtocolHandler(udp.ProtocolNumber, u.HandlePacket)
}

func (d *Device) admit(id stack.TransportEndpointID, protocol string) *incoming {
	d.mu.Lock()
	defer d.mu.Unlock()
	// Two members can publish the same port back to each other. Never
	// feed a virtual request back into our own wildcard listener.
	if l := d.listeners[id.Local.Port()]; l != nil && (l.Protocol == "both" || l.Protocol == protocol) {
		return nil
	}
	remote := id.Remote.Addr()
	if d.ctx.Err() != nil || len(d.incoming) >= maxIncoming || id.Local.Addr() != d.ip ||
		!validPeer(d.ip, remote, id.Local.Port()) {
		return nil
	}
	ctx, cancel := context.WithCancel(d.ctx)
	f := &incoming{ctx: ctx, cancel: cancel, slot: remote.As4()[3]}
	d.incoming[f] = struct{}{}
	d.workers.Add(1)
	return f
}

func (d *Device) finish(f *incoming) {
	f.cancel()
	d.mu.Lock()
	delete(d.incoming, f)
	d.mu.Unlock()
	d.workers.Done()
}

func (f *incoming) dial(protocol string, port uint16) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 3 * time.Second}
	return dialer.DialContext(f.ctx, protocol, "127.0.0.1:"+strconv.Itoa(int(port)))
}

// The TCP forwarder already invokes this callback on its own goroutine.
// Refuse a closed destination before acknowledging the virtual connection.
func (d *Device) acceptTCP(r *tcp.ForwarderRequest) {
	id := r.ID()
	f := d.admit(id, "tcp")
	if f == nil {
		r.Complete(d.ctx.Err() == nil)
		return
	}
	defer d.finish(f)
	local, err := f.dial("tcp4", id.Local.Port())
	if err != nil {
		r.Complete(f.ctx.Err() == nil)
		return
	}
	defer local.Close()
	if f.ctx.Err() != nil {
		r.Complete(false)
		return
	}
	var queue waiter.Queue
	ep, problem := r.CreateEndpoint(&queue)
	r.Complete(problem != nil && f.ctx.Err() == nil)
	if problem != nil {
		return
	}
	peer := gonet.NewTCPConn(&queue, ep)
	defer func() { _ = peer.Close() }()
	pipe(f.ctx, peer, local)
}

// Register the endpoint synchronously so consecutive datagrams on one tuple
// use one socket. The first datagram is queued by CreateEndpoint.
func (d *Device) acceptUDP(r *udp.ForwarderRequest) bool {
	id := r.ID()
	f := d.admit(id, "udp")
	if f == nil {
		return false
	}
	var queue waiter.Queue
	ep, problem := r.CreateEndpoint(&queue)
	if problem != nil {
		d.finish(f)
		return false
	}
	go func() {
		defer d.finish(f)
		peer := gonet.NewUDPConn(&queue, ep)
		defer func() { _ = peer.Close() }()
		local, err := f.dial("udp4", id.Local.Port())
		if err != nil {
			return
		}
		defer local.Close()
		pumpDatagrams(f.ctx, peer, local, d.mtu-28)
	}()
	return true
}

func duplex(ctx context.Context, a, b net.Conn, transfer func(dst, src net.Conn, closeBoth func())) {
	closeBoth := func() { a.Close(); b.Close() }
	defer context.AfterFunc(ctx, closeBoth)()
	done := make(chan struct{})
	go func() { defer close(done); transfer(a, b, closeBoth) }()
	transfer(b, a, closeBoth)
	<-done
}

func pumpDatagrams(ctx context.Context, a, b net.Conn, mtu int) {
	renew := func() {
		expiry := time.Now().Add(udpIdle)
		_ = a.SetReadDeadline(expiry)
		_ = b.SetReadDeadline(expiry)
	}
	renew()
	duplex(ctx, a, b, func(dst, src net.Conn, closeBoth func()) {
		defer closeBoth()
		buf := make([]byte, mtu+1)
		for ctx.Err() == nil {
			n, err := src.Read(buf)
			if err != nil {
				return
			}
			if n > mtu {
				continue
			}
			renew()
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
	})
}

// Preserve TCP half-close, for example a service that replies only after EOF.
func pipe(ctx context.Context, a, b net.Conn) {
	duplex(ctx, a, b, func(dst, src net.Conn, closeBoth func()) {
		if _, err := io.Copy(dst, src); err != nil {
			closeBoth()
			return
		}
		if w, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = w.CloseWrite()
		}
	})
}
