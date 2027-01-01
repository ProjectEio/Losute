package loopback

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// A LAN listener belongs to one member for the lifetime of its current
// virtual address. A new occupant of that address never inherits it.
type Share struct {
	PeerID                 string
	ListenPort, TargetPort uint16
	Protocol               string
}

type listener struct {
	Share
	device      *Device
	destination netip.AddrPort
	networks    func() []netip.Prefix
	ctx         context.Context
	cancel      context.CancelFunc
	tcp         *net.TCPListener
	udp         *net.UDPConn
}

func (d *Device) Listen(rule Share, peer netip.Addr, networks func() []netip.Prefix) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ctx.Err() != nil {
		return net.ErrClosed
	}
	if rule.ListenPort == 0 || !validPeer(d.ip, peer, rule.TargetPort) {
		return errors.New("请选择有效成员，端口范围为 1–65535")
	}
	if rule.Protocol != "tcp" && rule.Protocol != "udp" && rule.Protocol != "both" {
		return errors.New("请选择 TCP、UDP 或两者")
	}
	if d.listeners[rule.ListenPort] != nil {
		return errors.New("手机端口已用于其他映射，请换一个端口")
	}

	l := &listener{Share: rule, device: d, destination: netip.AddrPortFrom(peer, rule.TargetPort), networks: networks}
	port := int(rule.ListenPort)
	if rule.Protocol != "udp" {
		tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: port})
		if err != nil {
			return fmt.Errorf("无法监听 TCP %d，请换一个手机端口：%w", port, err)
		}
		l.tcp = tcp
	}
	if rule.Protocol != "tcp" {
		udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: port})
		if err != nil {
			if l.tcp != nil {
				l.tcp.Close()
			}
			return fmt.Errorf("无法监听 UDP %d，请换一个手机端口：%w", port, err)
		}
		l.udp = udp
	}
	l.ctx, l.cancel = context.WithCancel(d.ctx)
	if d.listeners == nil {
		d.listeners = make(map[uint16]*listener)
	}
	d.listeners[rule.ListenPort] = l
	if l.tcp != nil {
		d.workers.Go(l.serveTCP)
	}
	if l.udp != nil {
		d.workers.Go(l.serveUDP)
	}
	return nil
}

func (d *Device) Shares() []Share {
	d.mu.Lock()
	defer d.mu.Unlock()
	var rules []Share
	for _, l := range d.listeners {
		rules = append(rules, l.Share)
	}
	slices.SortFunc(rules, func(a, b Share) int { return int(a.ListenPort) - int(b.ListenPort) })
	return rules
}

func (d *Device) Unlisten(peerID string, port uint16) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	l := d.listeners[port]
	if l == nil || l.PeerID != peerID {
		return errors.New("映射已关闭或成员已离开")
	}
	l.stop()
	return nil
}

// Called under Device.mu. Release both host ports before returning to the UI.
func (l *listener) stop() {
	delete(l.device.listeners, l.ListenPort)
	l.cancel()
	if l.tcp != nil {
		l.tcp.Close()
	}
	if l.udp != nil {
		_ = l.udp.Close()
	}
}

func (l *listener) ended() {
	d := l.device
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.listeners[l.ListenPort] == l {
		l.stop()
	}
}

// Binding all IPv4 interfaces must not publish a member's service to the
// public Internet. Read the current directly attached subnets on each use.
func (l *listener) accepts(addr netip.Addr) bool {
	if addr.IsLoopback() {
		return true
	}
	for _, subnet := range l.networks() {
		if subnet.Bits() > 0 && subnet.Contains(addr) {
			return true
		}
	}
	return false
}

func (l *listener) serveTCP() {
	var clients sync.WaitGroup
	defer clients.Wait()
	defer l.ended()
	slots := make(chan struct{}, maxIncoming)
	for {
		local, err := l.tcp.AcceptTCP()
		if err != nil {
			return
		}
		if !l.accepts(local.RemoteAddr().(*net.TCPAddr).AddrPort().Addr()) {
			_ = local.Close()
			continue
		}
		select {
		case slots <- struct{}{}:
			clients.Go(func() {
				defer func() { <-slots }()
				defer func() { _ = local.Close() }()
				ctx, cancel := context.WithTimeout(l.ctx, 10*time.Second)
				remote, err := l.device.Dial(ctx, "tcp", l.destination)
				cancel()
				if err != nil {
					return
				}
				defer remote.Close()
				if l.ctx.Err() == nil {
					pipe(l.ctx, local, remote)
				}
			})
		default:
			_ = local.Close()
		}
	}
}
