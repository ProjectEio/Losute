package loopback

import (
	"net"
	"net/netip"
	"testing"

	"losute/internal/vnet"
)

func TestLANClientScope(t *testing.T) {
	lan := []netip.Prefix{netip.MustParsePrefix("192.168.5.9/25")}
	l := listener{networks: func() []netip.Prefix { return lan }}
	for _, addr := range []string{"127.0.0.1", "192.168.5.122"} {
		if !l.accepts(netip.MustParseAddr(addr)) {
			t.Fatal("refused", addr)
		}
	}
	for _, addr := range []string{"192.168.5.180", "192.168.6.1", "203.0.113.8", "10.1.1.2"} {
		if l.accepts(netip.MustParseAddr(addr)) {
			t.Fatal("accepted", addr)
		}
	}
	lan = nil
	if l.accepts(netip.MustParseAddr("192.168.5.122")) {
		t.Fatal("retained previous network")
	}
}

func TestLANWildcardBind(t *testing.T) {
	dev, err := Open(t.Context(), vnet.Endpoint{IP: [4]byte{10, 0, 5, 1}}, 1500)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*Device)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	ln.Close()
	rule := Share{PeerID: "target", ListenPort: port, TargetPort: 9000, Protocol: "both"}
	if err := d.Listen(rule, netip.MustParseAddr("10.0.5.2"), func() []netip.Prefix { return nil }); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	l := d.listeners[port]
	tcp := l.tcp.Addr().(*net.TCPAddr).AddrPort()
	udp := l.udp.LocalAddr().(*net.UDPAddr).AddrPort()
	d.mu.Unlock()
	if tcp != udp || tcp.Addr() != netip.IPv4Unspecified() || tcp.Port() != port {
		t.Fatal("expected wildcard TCP and UDP listeners on the same port", tcp, udp)
	}
	if err := d.SetIP([4]byte{10, 0, 5, 3}); err != nil || len(d.Shares()) != 0 {
		t.Fatal("retained listener across IP change", err)
	}
}
