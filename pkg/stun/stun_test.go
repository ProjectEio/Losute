package stun

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	pion "github.com/pion/stun/v4"
)

func TestSTUNIPv4AndIPv6RoundTrip(t *testing.T) {
	tx := NewTxID()
	for _, raw := range []string{"203.0.113.99:45678", "[2001:db8::1234]:51820"} {
		addr, err := net.ResolveUDPAddr("udp", raw)
		if err != nil {
			t.Fatalf("resolve %s: %v", raw, err)
		}
		pkt, err := BuildBindingResponse(tx, addr)
		if err != nil {
			t.Fatalf("build %s: %v", raw, err)
		}
		gotTx, gotAddr, err := ParseBindingResponse(pkt)
		if err != nil {
			t.Fatalf("parse %s: %v", raw, err)
		}
		if gotTx != tx {
			t.Fatalf("tx mismatch")
		}
		if gotAddr.String() != addr.String() {
			t.Fatalf("addr mismatch: got %s, want %s", gotAddr.String(), addr.String())
		}
		// An independent decoder catches symmetric mistakes in our encoder
		// and parser that a round trip alone would miss.
		message := &pion.Message{Raw: pkt}
		var external pion.XORMappedAddress
		if err := message.Decode(); err != nil {
			t.Fatal(err)
		}
		if err := external.GetFrom(message); err != nil || !external.IP.Equal(addr.IP) || external.Port != addr.Port {
			t.Fatalf("Pion decoded %v: %v", external, err)
		}
	}
}

func TestBindingComparison(t *testing.T) {
	ep := netip.MustParseAddrPort
	a, b := ep("192.0.2.1:3478"), ep("192.0.2.2:3478")
	x, y, z := ep("203.0.113.3:5001"), ep("203.0.113.3:5002"), ep("203.0.113.4:5001")
	previous := Bindings{a: x, b: y}
	for _, tc := range []struct {
		b       Bindings
		mode    string
		changes int
	}{
		{nil, "unknown", 0}, {Bindings{b: y}, "single", 0}, {Bindings{ep("192.0.2.3:3478"): z}, "single", 0},
		{Bindings{a: x, b: x}, "consistent", 1}, {previous, "variable-port", 0}, {Bindings{a: z, b: x}, "rainbow", 1},
	} {
		if v, _ := tc.b.Analyze([]netip.AddrPort{a, b, ep("192.0.2.3:3478")}, previous); v.Mode != tc.mode || v.Changes != tc.changes {
			t.Fatal(v)
		}
	}
}

func TestObservationMatchesSenderAndTransaction(t *testing.T) {
	socket := func() *net.UDPConn {
		c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	client, server, other := socket(), socket(), socket()
	dst := server.LocalAddr().(*net.UDPAddr).AddrPort()
	dst = netip.AddrPortFrom(dst.Addr().Unmap(), dst.Port())
	go func() {
		var buf [1500]byte
		n, src, err := server.ReadFromUDP(buf[:])
		if err != nil {
			return
		}
		tx, _ := ParseBindingRequest(buf[:n])
		send := func(c *net.UDPConn, id [12]byte, port int) {
			packet, _ := BuildBindingResponse(id, &net.UDPAddr{IP: net.IPv4(203, 0, 113, 1), Port: port})
			_, _ = c.WriteToUDP(packet, src)
		}
		send(other, tx, 6001)
		send(server, NewTxID(), 6002)
		send(server, tx, 6003)
	}()
	alias := netip.AddrPortFrom(netip.AddrFrom16(dst.Addr().As16()), dst.Port())
	results, err := Observe(t.Context(), client, []netip.AddrPort{alias, alias}, time.Second, false)
	if err != nil || len(results.Bindings) != 1 || results.RTT[dst] <= 0 || results.Bindings[dst].Port() != 6003 {
		t.Fatal(results, err)
	}
	view, latest := results.Analyze([]netip.AddrPort{alias}, nil)
	if view.Pattern != "single" || latest != results.Bindings[dst] {
		t.Fatal("mapped server disappeared during analysis", view, latest)
	}
}

func TestMappedAddressAfterPadding(t *testing.T) {
	tx := NewTxID()
	for _, ip := range []net.IP{net.ParseIP("192.0.2.5").To4(), net.ParseIP("2001:db8::1")} {
		packet := bindingPacket(BindingResponse, tx, 16+len(ip))
		// One-byte attribute padded to four bytes, then MAPPED-ADDRESS.
		copy(packet[HeaderSize:], []byte{0x80, 0x22, 0, 1, 42, 0, 0, 0})
		attr := packet[HeaderSize+8:]
		binary.BigEndian.PutUint16(attr, AttrMappedAddress)
		binary.BigEndian.PutUint16(attr[2:], uint16(4+len(ip)))
		attr[5] = 1
		if len(ip) == net.IPv6len {
			attr[5] = 2
		}
		binary.BigEndian.PutUint16(attr[6:], 3478)
		copy(attr[8:], ip)
		original := bytes.Clone(packet)
		id, a, err := ParseBindingResponse(packet)
		if err != nil || id != tx || !a.IP.Equal(ip) || a.Port != 3478 {
			t.Fatal(id, a, err)
		}
		a.IP[0] ^= 1
		if !bytes.Equal(packet, original) {
			t.Fatal("address aliases input")
		}
		binary.BigEndian.PutUint16(attr[2:], 65535)
		if _, _, err := ParseBindingResponse(packet); !errors.Is(err, ErrNotSTUN) {
			t.Fatal("truncated attribute accepted")
		}
	}
}

func TestBindingHeader(t *testing.T) {
	tx := NewTxID()
	p := BuildBindingRequest(tx)
	if id, err := ParseBindingRequest(p); err != nil || id != tx {
		t.Fatal(id, err)
	}
	for _, packet := range [][]byte{p[:19], bindingPacket(BindingResponse, tx, 0), bindingPacket(BindingRequest, tx, 4)[:HeaderSize], bindingPacket(BindingRequest, tx, 3)} {
		if _, err := ParseBindingRequest(packet); !errors.Is(err, ErrNotSTUN) {
			t.Fatal("invalid header accepted")
		}
	}
}

func TestLatestBindingFollowsQueryOrder(t *testing.T) {
	ep := netip.MustParseAddrPort
	a, b, c := ep("192.0.2.1:3478"), ep("192.0.2.2:3478"), ep("192.0.2.3:3478")
	bindings := Bindings{a: ep("203.0.113.1:40001"), b: ep("203.0.113.1:40003")}
	view, latest := bindings.Analyze([]netip.AddrPort{b, a}, nil)
	if view.Delta != -2 || latest != bindings[a] {
		t.Fatal(view, latest)
	}
	view, latest = bindings.Analyze([]netip.AddrPort{a, b, c}, nil)
	if view.Pattern != "incomplete" || view.Delta != 0 || latest != bindings[b] {
		t.Fatal(view, latest)
	}
}
