package tcpopen

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"runtime"
	"testing"
	"time"
)

func TestBuildAndParseTCPSYNv4(t *testing.T) {
	src := netip.MustParseAddrPort("192.168.2.106:45678")
	dst := netip.MustParseAddrPort("111.55.152.83:21556")
	pkt := buildTCPSYN(src, dst, prePunchTTL, 0x11223344)
	if len(pkt) != 52 {
		t.Fatalf("unexpected IPv4 SYN len %d", len(pkt))
	}
	if pkt[8] != prePunchTTL {
		t.Fatalf("got TTL %d, want %d", pkt[8], prePunchTTL)
	}
	// Verify IPv4 header checksum sums to 0.
	if ck := inetChecksum(pkt[:20]); ck != 0 {
		t.Fatalf("invalid IPv4 header checksum residual: 0x%04x", ck)
	}
	// Verify TCP pseudo-header + segment checksum sums to 0.
	var pseudo [12 + 32]byte
	copy(pseudo[0:8], pkt[12:20])
	pseudo[9] = 6
	binary.BigEndian.PutUint16(pseudo[10:12], 32)
	copy(pseudo[12:], pkt[20:])
	if ck := inetChecksum(pseudo[:]); ck != 0 {
		t.Fatalf("invalid IPv4 TCP checksum residual: 0x%04x", ck)
	}

	gotSrc, gotDst, flags, ok := parseTCPPacket(pkt)
	if !ok || gotSrc != src || gotDst != dst || flags != tcpFlagSYN {
		t.Fatalf("parse mismatch: ok=%v src=%v dst=%v flags=0x%02x", ok, gotSrc, gotDst, flags)
	}
}

func TestBuildAndParseTCPSYNv6(t *testing.T) {
	src := netip.MustParseAddrPort("[240e:39d:30:6130::1]:45678")
	dst := netip.MustParseAddrPort("[2409:8962:ba9b:19b0::2]:21556")
	pkt := buildTCPSYN(src, dst, prePunchTTL, 0x55667788)
	if len(pkt) != 72 {
		t.Fatalf("unexpected IPv6 SYN len %d", len(pkt))
	}
	if pkt[7] != prePunchTTL {
		t.Fatalf("got HopLimit %d, want %d", pkt[7], prePunchTTL)
	}
	var pseudo [40 + 32]byte
	copy(pseudo[0:32], pkt[8:40])
	binary.BigEndian.PutUint32(pseudo[32:36], 32)
	pseudo[39] = 6
	copy(pseudo[40:], pkt[40:])
	if ck := inetChecksum(pseudo[:]); ck != 0 {
		t.Fatalf("invalid IPv6 TCP checksum residual: 0x%04x", ck)
	}

	gotSrc, gotDst, flags, ok := parseTCPPacket(pkt)
	if !ok || gotSrc != src || gotDst != dst || flags != tcpFlagSYN {
		t.Fatalf("parse mismatch: ok=%v src=%v dst=%v flags=0x%02x", ok, gotSrc, gotDst, flags)
	}
}

func TestBuildTCPSYNRejectsMismatchedFamilies(t *testing.T) {
	v4 := netip.MustParseAddrPort("192.168.2.106:45678")
	v6 := netip.MustParseAddrPort("[2409:8962::1]:21556")
	unspec4 := netip.MustParseAddrPort("0.0.0.0:45678")
	unspec6 := netip.MustParseAddrPort("[::]:45678")
	for _, tc := range [][2]netip.AddrPort{{v4, v6}, {unspec4, v4}, {v4, unspec4}, {unspec6, v6}, {v6, unspec6}} {
		if pkt := buildTCPSYN(tc[0], tc[1], prePunchTTL, 1); pkt != nil {
			t.Fatalf("expected nil for %v -> %v, got %d bytes", tc[0], tc[1], len(pkt))
		}
	}
	if pkt := buildTCPSYN(v4, v4, 0, 1); pkt != nil {
		t.Fatalf("expected nil for ttl=0, got %d bytes", len(pkt))
	}
}

func TestParseTCPPacketEdgeCases(t *testing.T) {
	base := buildTCPSYN(
		netip.MustParseAddrPort("101.207.32.55:14000"),
		netip.MustParseAddrPort("111.55.152.83:21556"),
		64, 1,
	)

	// IPv4 with RST|ACK flag
	rst := append([]byte(nil), base...)
	rst[20+13] = tcpFlagRST | tcpFlagACK
	_, _, flags, ok := parseTCPPacket(rst)
	if !ok || flags != (tcpFlagRST|tcpFlagACK) {
		t.Fatalf("RST|ACK parse failed: ok=%v flags=0x%02x", ok, flags)
	}

	// IPv4 with 4-byte IP option (IHL=6 -> 24 bytes)
	optPkt := make([]byte, 24+20)
	copy(optPkt[:20], base[:20])
	optPkt[0] = 0x46 // IHL=6
	copy(optPkt[24:], base[20:40])
	optPkt[24+13] = tcpFlagRST
	s, d, f, ok := parseTCPPacket(optPkt)
	if !ok || s.Port() != 14000 || d.Port() != 21556 || f != tcpFlagRST {
		t.Fatalf("IHL=6 parse failed: ok=%v src=%v dst=%v flags=0x%02x", ok, s, d, f)
	}

	// Rejected cases: truncated, UDP proto, fragmented IPv4, bad version, short IPv6
	badUDP := append([]byte(nil), base...)
	badUDP[9] = 17
	badFrag := append([]byte(nil), base...)
	binary.BigEndian.PutUint16(badFrag[6:8], 0x0008) // non-zero fragment offset
	badVer := append([]byte(nil), base...)
	badVer[0] = 0x35
	shortV6 := make([]byte, 59)
	shortV6[0] = 0x60
	shortV6[6] = 6

	for name, pkt := range map[string][]byte{
		"truncated": base[:39],
		"udp":       badUDP,
		"fragment":  badFrag,
		"bad_ver":   badVer,
		"short_v6":  shortV6,
	} {
		if _, _, _, ok := parseTCPPacket(pkt); ok {
			t.Fatalf("accepted invalid packet %s", name)
		}
	}
}

func TestPunchShieldSafety(t *testing.T) {
	// Never attach WinDivert to loopback, private, unspecified, or invalid IPs.
	for _, ip := range []netip.Addr{
		{},
		netip.MustParseAddr("0.0.0.0"),
		netip.MustParseAddr("127.0.0.1"),
		netip.MustParseAddr("::1"),
		netip.MustParseAddr("192.168.2.106"),
		netip.MustParseAddr("10.155.73.217"),
		netip.MustParseAddr("fe80::1"),
	} {
		if s := openPunchShield(ip, 45000); s != nil {
			s.Close()
			t.Fatalf("opened punchShield for non-public IP %v", ip)
		}
	}
	var nilShield *punchShield
	if nilShield.InjectSYN(netip.MustParseAddrPort("192.168.2.106:45000"), netip.MustParseAddrPort("111.55.152.83:21556"), prePunchTTL) {
		t.Fatal("nil shield reported successful injection")
	}
	nilShield.Close()
}

func TestBindingResetCloseSendsRST(t *testing.T) {
	peerErr := make(chan error, 1)
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			peerErr <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		res, err := bindingResponse(c)
		if err != nil {
			peerErr <- err
			return
		}
		if _, err := c.Write(res); err != nil {
			peerErr <- err
			return
		}
		var buf [1]byte
		_, err = c.Read(buf[:])
		peerErr <- err
	}()

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	b, err := Discover(ctx, ln.Addr().String(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ResetClose(); err != nil {
		t.Fatalf("ResetClose: %v", err)
	}
	err = <-peerErr
	if err == nil || errors.Is(err, io.EOF) {
		// On Windows/Linux loopback, SO_LINGER=0 must trigger RST (not graceful EOF).
		if runtime.GOOS == "windows" || runtime.GOOS == "linux" {
			t.Fatalf("expected RST error after ResetClose, got %v", err)
		}
	}
}
