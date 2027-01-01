package direct

import (
	"bytes"
	"io"
	"net"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"losute/internal/loopback"
)

func freeLANPort(t *testing.T) uint16 {
	t.Helper()
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	return uint16(tcp.Addr().(*net.TCPAddr).Port)
}

func TestLANPortForward(t *testing.T) {
	members := loopbackMembers(t, "phone", "target")
	phone, target := members[0], members[1]
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	service := tcp.Addr().(*net.TCPAddr).Port
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: service})
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	go func() {
		conn, err := tcp.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(10 * time.Second))
		data, err := io.ReadAll(conn)
		if err == nil {
			_, _ = conn.Write(data)
		}
	}()
	go func() {
		var b [1500]byte
		for {
			n, src, err := udp.ReadFrom(b[:])
			if err != nil {
				return
			}
			if _, err = udp.WriteTo(b[:n], src); err != nil {
				return
			}
		}
	}()

	rule := loopback.Share{PeerID: target.id, ListenPort: freeLANPort(t), TargetPort: uint16(service), Protocol: "both"}
	if err := phone.OpenPort(rule); err != nil {
		t.Fatal(err)
	}
	if got := phone.Status().Shares; len(got) != 1 || got[0] != rule {
		t.Fatal(got)
	}
	if phone.OpenPort(rule) == nil || phone.ClosePort("other", rule.ListenPort) == nil {
		t.Fatal("incorrect ownership")
	}
	address := "127.0.0.1:" + strconv.Itoa(int(rule.ListenPort))
	conn, err := net.DialTimeout("tcp4", address, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	data := bytes.Repeat([]byte("mapped TCP"), 3220)
	if _, err := conn.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(conn); err != nil || !bytes.Equal(got, data) {
		t.Fatal("TCP half close", len(got), err)
	}
	var clients [3]net.Conn
	for i := range clients {
		c, err := net.Dial("udp4", address)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		clients[i] = c
		c.SetDeadline(time.Now().Add(6 * time.Second))
		if _, err := c.Write(bytes.Repeat([]byte{byte(i)}, roomMTU-28-i)); err != nil {
			t.Fatal(err)
		}
	}
	for i, c := range clients {
		var b [1500]byte
		n, err := c.Read(b[:])
		if err != nil || !bytes.Equal(b[:n], bytes.Repeat([]byte{byte(i)}, roomMTU-28-i)) {
			t.Fatal("UDP client", i, n, err)
		}
	}
	if err := phone.ClosePort(target.id, rule.ListenPort); err != nil {
		t.Fatal(err)
	}
	if len(phone.Status().Shares) != 0 {
		t.Fatal("still published")
	}
	if err := phone.OpenPort(rule); err != nil {
		t.Fatal(err)
	}
	target.Close()
	waitFor(t, func() bool { return len(phone.Status().Shares) == 0 })
	if c, err := net.DialTimeout("tcp4", address, time.Second); err == nil {
		c.Close()
		t.Fatal("still listening after departure")
	}
}

func TestLANPortValidation(t *testing.T) {
	members := loopbackMembers(t, "phone", "target")
	phone, target := members[0], members[1]
	busy, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := uint16(busy.LocalAddr().(*net.UDPAddr).Port)
	for _, rule := range []loopback.Share{
		{PeerID: "missing", ListenPort: port, TargetPort: 80, Protocol: "tcp"},
		{PeerID: target.id, TargetPort: 80, Protocol: "tcp"},
		{PeerID: target.id, ListenPort: port, Protocol: "tcp"},
		{PeerID: target.id, ListenPort: port, TargetPort: 80, Protocol: "bad"},
		{PeerID: target.id, ListenPort: port, TargetPort: 80, Protocol: "both"},
	} {
		if err := phone.OpenPort(rule); err == nil {
			t.Fatal("unexpected listener", rule)
		}
	}
	if len(phone.Status().Shares) != 0 {
		t.Fatal("partial publication")
	}
	rule := loopback.Share{PeerID: target.id, ListenPort: port, TargetPort: 80, Protocol: "tcp"}
	if err := phone.OpenPort(rule); err != nil {
		t.Fatal("TCP rollback", err)
	}
	phone.Close()
	c, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero, Port: int(port)})
	if err != nil {
		t.Fatal("listener survived session", err)
	}
	c.Close()
}

func TestLANPortAddresses(t *testing.T) {
	members := loopbackMembers(t, "phone", "target")
	phone, target := members[0], members[1]
	phone.plan.Load().Snapshot.LAN = []netip.Prefix{netip.MustParsePrefix("192.168.5.9/24")}
	rule := loopback.Share{PeerID: target.id, ListenPort: freeLANPort(t), TargetPort: 80, Protocol: "udp"}
	if err := phone.OpenPort(rule); err != nil {
		t.Fatal(err)
	}
	if ips := phone.Status().LocalIPs; len(ips) != 1 || ips[0] != "192.168.5.9" {
		t.Fatal(ips)
	}
}
