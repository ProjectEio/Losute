package direct

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

// Both ends use the production userspace IP stack, two real loopback
// listeners and the normal encrypted ICE transport.
func dialMember(t *testing.T, s *Session, ip, network string, port int) (net.Conn, error) {
	t.Helper()
	s.mu.Lock()
	device := s.lan.device.mapper
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	return device.Dial(ctx, network, netip.AddrPortFrom(netip.MustParseAddr(ip), uint16(port)))
}

func loopbackMembers(t *testing.T, names ...string) []*Session {
	t.Helper()
	opts := Options{Name: names[0], Access: Mapping, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	host, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(host.Close)
	all := []*Session{host}
	for _, name := range names[1:] {
		opts.Name = name
		client, err := Join(t.Context(), opts, host.Status().Code)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		all = append(all, client)
	}
	waitFor(t, func() bool {
		for _, s := range all {
			v := s.Status()
			if len(v.Peers) != len(all)-1 {
				return false
			}
			for _, p := range v.Peers {
				if p.Plan.Primary == "" {
					return false
				}
			}
		}
		return true
	})
	return all
}

// Both users can have the same default Android nickname. Chat alignment
// must be based on the local delivery direction, including direct messages.
func TestMessageDirection(t *testing.T) {
	all := loopbackMembers(t, "Android", "Android")
	a, b := all[0], all[1]
	if err := a.SendMessage("", "broadcast"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) == 1 })
	if err := b.SendMessage(a.id, "reply"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(a.Status().Messages) == 2 })
	for i, s := range all {
		got := s.Status().Messages
		if len(got) != 2 || got[0].Mine != (i == 0) || got[1].Mine != (i == 1) {
			t.Fatalf("wrong message direction on member %d: %+v", i, got)
		}
		if got[0].FromIP != a.Status().LAN.IP || got[1].FromIP != b.Status().LAN.IP {
			t.Fatalf("wrong sender address on member %d: %+v", i, got)
		}
	}
}

func TestMessageHistory(t *testing.T) {
	var s Session
	for i := range 65 {
		s.addMessage(Message{Text: "hello"})
		if last := s.messages[len(s.messages)-1]; last.ID != uint64(i+1) {
			t.Fatalf("message %d has ID %d", i, last.ID)
		}
	}
	if len(s.messages) != 40 || s.messages[0].ID != 26 {
		t.Fatalf("unexpected history length %d, first ID %d", len(s.messages), s.messages[0].ID)
	}
}

func TestLoopbackNetwork(t *testing.T) {
	all := loopbackMembers(t, "client", "server")
	a, b := all[0], all[1]
	ip := b.Status().LAN.IP
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		c, err := listener.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(8 * time.Second))
		if p, err := io.ReadAll(io.LimitReader(c, 100000)); err == nil {
			_, _ = c.Write(p)
		}
	}()
	conn, err := dialMember(t, a, ip, "tcp", listener.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(8 * time.Second))
	payload := bytes.Repeat([]byte("network-over-loopback"), 2400)
	if _, err := conn.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := conn.(interface{ CloseWrite() error }).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if data, err := io.ReadAll(conn); err != nil || !bytes.Equal(data, payload) {
		t.Fatalf("TCP response length %d, err %v, mappings %+v / %+v", len(data), err, a.Status().ActiveServices, b.Status().ActiveServices)
	}
	sock, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	go func() {
		var p [2048]byte
		for {
			n, from, err := sock.ReadFrom(p[:])
			if err != nil {
				return
			}
			if _, err = sock.WriteTo(p[:n], from); err != nil {
				return
			}
		}
	}()
	port := sock.LocalAddr().(*net.UDPAddr).Port
	var clients [3]net.Conn
	for i := range clients {
		c, err := dialMember(t, a, ip, "udp", port)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		clients[i] = c
	}
	for j := 0; j < 2; j++ {
		var packets [len(clients)][]byte
		for i, c := range clients {
			packets[i] = bytes.Repeat([]byte{byte(1 + i + j)}, roomMTU-28-i)
			if _, err := c.Write(packets[i]); err != nil {
				t.Fatal(err)
			}
		}
		for i, c := range clients {
			var reply [2048]byte
			n, err := c.Read(reply[:])
			if err != nil || !bytes.Equal(reply[:n], packets[i]) {
				t.Logf("pass %d, %+v / %+v", j, a.Status().LAN, b.Status().LAN)
				t.Fatalf("UDP response %d, length %d, err %v, mappings %+v / %+v", i, n, err, a.Status().ActiveServices, b.Status().ActiveServices)
			}
		}
	}
	if b.Status().ActiveServices < 3 {
		t.Fatal("missing incoming UDP associations")
	}
	a.Close()
	waitFor(t, func() bool { return b.Status().ActiveServices == 0 })
}

// The service starts after everyone has joined. Two members can use the
// same port at once and one departure closes only that member's stream.
func TestLoopbackMultipleMembers(t *testing.T) {
	all := loopbackMembers(t, "server", "one", "two")
	server := all[0]
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	var clients, locals [2]net.Conn
	for i, member := range all[1:] {
		clients[i], err = dialMember(t, member, server.Status().LAN.IP, "tcp", listener.Addr().(*net.TCPAddr).Port)
		if err != nil {
			t.Fatal(err)
		}
		defer clients[i].Close()
		listener.SetDeadline(time.Now().Add(4 * time.Second))
		locals[i], err = listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		defer locals[i].Close()
	}
	check := func(i int, msg string) {
		t.Helper()
		clients[i].SetWriteDeadline(time.Now().Add(4 * time.Second))
		locals[i].SetReadDeadline(time.Now().Add(4 * time.Second))
		if _, err := io.WriteString(clients[i], msg); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len(msg))
		if _, err := io.ReadFull(locals[i], got); err != nil || string(got) != msg {
			t.Fatalf("member %d, read %q, err %v", i, got, err)
		}
	}
	check(0, "first")
	check(1, "second")
	all[1].Close()
	waitFor(t, func() bool { return server.Status().ActiveServices == 1 })
	locals[0].SetReadDeadline(time.Now().Add(2 * time.Second))
	if n, err := locals[0].Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("departed member still connected: n=%d err=%v", n, err)
	}
	check(1, "still connected")
	all[2].Close()
	waitFor(t, func() bool { return server.Status().ActiveServices == 0 })
}
