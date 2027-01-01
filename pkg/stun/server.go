package stun

import (
	"net"
)

// ServeSTUN runs a pure STUN responder on conn. It NEVER forwards user data (zero relay).
func ServeSTUN(conn net.PacketConn, stop <-chan struct{}) {
	if stop != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-stop:
				_ = conn.Close()
			case <-done:
			}
		}()
	}
	buf := make([]byte, 1500)
	for {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			return
		}
		txID, err := ParseBindingRequest(buf[:n])
		if err != nil {
			continue
		}
		udpAddr, ok := addr.(*net.UDPAddr)
		if !ok {
			udpAddr, err = net.ResolveUDPAddr("udp", addr.String())
			if err != nil {
				continue
			}
		}
		resp, err := BuildBindingResponse(txID, udpAddr)
		if err != nil {
			continue
		}
		_, _ = conn.WriteTo(resp, addr)
	}
}
