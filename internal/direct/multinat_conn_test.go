package direct

import (
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/transport/v5"
)

type multiSock struct {
	router    *multiRouter
	localPort uint16
	localAddr *net.UDPAddr
	inbox     chan multiPacket
	closed    atomic.Bool
	closeCh   chan struct{}
	dlMu      sync.Mutex
	readDL    time.Time
	changed   chan struct{}
}

func (s *multiSock) LocalAddr() net.Addr              { return s.localAddr }
func (s *multiSock) RemoteAddr() net.Addr             { return nil }
func (s *multiSock) SetReadBuffer(int) error          { return transport.ErrNotSupported }
func (s *multiSock) SetWriteBuffer(int) error         { return transport.ErrNotSupported }
func (s *multiSock) Read([]byte) (int, error)         { return 0, transport.ErrNotSupported }
func (s *multiSock) Write([]byte) (int, error)        { return 0, transport.ErrNotSupported }
func (s *multiSock) SetWriteDeadline(time.Time) error { return nil }
func (s *multiSock) SetDeadline(t time.Time) error    { return s.SetReadDeadline(t) }
func (s *multiSock) SetReadDeadline(t time.Time) error {
	s.dlMu.Lock()
	defer s.dlMu.Unlock()
	if s.closed.Load() {
		return net.ErrClosed
	}
	if !s.readDL.Equal(t) {
		s.readDL = t
		close(s.changed)
		s.changed = make(chan struct{})
	}
	return nil
}
func (s *multiSock) Close() error {
	if s.closed.CompareAndSwap(false, true) {
		close(s.closeCh)
		s.router.mu.Lock()
		delete(s.router.socks, s.localPort)
		s.router.mu.Unlock()
	}
	return nil
}
func (s *multiSock) WriteTo(p []byte, addr net.Addr) (int, error) {
	if s.closed.Load() {
		return 0, net.ErrClosed
	}
	udp, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, net.InvalidAddrError("not udp")
	}
	s.router.send(s.localPort, p, udp)
	return len(p), nil
}
func (s *multiSock) WriteToUDP(b []byte, a *net.UDPAddr) (int, error) { return s.WriteTo(b, a) }
func (s *multiSock) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		if s.closed.Load() {
			return 0, nil, net.ErrClosed
		}
		s.dlMu.Lock()
		dl, ch := s.readDL, s.changed
		s.dlMu.Unlock()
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
		case pkt := <-s.inbox:
			if timer != nil {
				timer.Stop()
			}
			return copy(p, pkt.data), pkt.from, nil
		case <-s.closeCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, nil, net.ErrClosed
		case <-ch:
			if timer != nil {
				timer.Stop()
			}
		case <-timeout:
		}
	}
}
func (s *multiSock) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	n, addr, err := s.ReadFrom(b)
	udp, _ := addr.(*net.UDPAddr)
	return n, udp, err
}
func (s *multiSock) ReadMsgUDP([]byte, []byte) (int, int, int, *net.UDPAddr, error) {
	return 0, 0, 0, nil, transport.ErrNotSupported
}
func (s *multiSock) WriteMsgUDP([]byte, []byte, *net.UDPAddr) (int, int, error) {
	return 0, 0, transport.ErrNotSupported
}
