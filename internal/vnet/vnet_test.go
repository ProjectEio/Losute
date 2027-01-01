package vnet

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"testing"
)

var (
	a = Endpoint{IP: [4]byte{10, 0, 192, 2}}
	b = Endpoint{IP: [4]byte{10, 0, 192, 3}}
)

func seg(protocol byte, src, dst uint16, size int) Segment {
	header := udpHeader
	if protocol == tcp {
		header = tcpHeader
	}
	s := make(Segment, 1+header+size)
	s[0] = protocol
	binary.BigEndian.PutUint16(s[1:], src)
	binary.BigEndian.PutUint16(s[3:], dst)
	if protocol == tcp {
		s[13], s[14] = 5<<4, 0x12
	} else {
		binary.BigEndian.PutUint16(s[5:], uint16(len(s)-1))
	}
	copy(s[1+header:], bytes.Repeat([]byte{0xf9}, size))
	return s
}

func datagram(port uint16, payload []byte) Segment {
	s := seg(udp, port, port, len(payload))
	copy(s[1+udpHeader:], payload)
	return s
}

func TestRebuild(t *testing.T) {
	for _, proto := range []byte{tcp, udp} {
		for _, size := range []int{0, 1, 2, 77, 1089} {
			for _, group := range []bool{false, true} {
				s := seg(proto, 51234, 32900, size)
				packet := b.Build(make([]byte, 1500), 2, group, s)
				if group && proto == tcp {
					if packet != nil {
						t.Fatal("broadcast TCP accepted")
					}
					continue
				}
				if checksum(packet[:20], 0) != 0 || checksum(packet[12:], uint32(proto)+uint32(len(packet)-20)) != 0 {
					t.Fatal("invalid checksum", proto, size)
				}
				dst, got := a.Parse(bytes.Clone(packet))
				if !bytes.Equal(got[1:], packet[20:]) || got[0] != proto || group != (dst == 255) || !group && dst != b.IP[3] {
					t.Fatal("round trip", proto, size, group)
				}

			}
		}
	}
}

func TestAddressIsolation(t *testing.T) {
	raw := b.Build(make([]byte, 1500), 2, false, datagram(32900, []byte("discovery")))
	for i := range len(raw) {
		if _, s := a.Parse(bytes.Clone(raw[:i])); s != nil {
			t.Fatal("truncated packet", i)
		}
	}
	for _, idx := range []int{0, 3, 6, 7, 9, 15, 16, 18, 19, 25} {
		packet := bytes.Clone(raw)
		packet[idx] ^= 1
		if _, s := a.Parse(packet); s != nil {
			t.Fatal("invalid field", idx)
		}
	}
	copy(raw[16:20], []byte{255, 255, 255, 255})
	if slot, s := a.Parse(raw); slot != 255 || string(s[1+udpHeader:]) != "discovery" {
		t.Fatal("limited broadcast")
	}
	for _, bad := range []Segment{nil, {udp}, seg(udp, 0, 45000, 3), seg(tcp, 40000, 0, 4), seg(1, 40000, 30000, 250)} {
		if b.Build(make([]byte, 1500), 2, false, bad) != nil {
			t.Fatal("malformed segment")
		}
	}
	for _, offset := range []byte{0, 4, 7, 15} {
		bad := seg(tcp, 50000, 32900, 4)
		bad[13] = offset << 4
		if b.Build(make([]byte, 1500), 2, false, bad) != nil {
			t.Fatal("TCP data offset", offset)
		}
	}
}

func TestEchoPacketFormat(t *testing.T) {
	request := Segment{icmp, 8, 0, 0, 0, 1, 2, 3, 4, 0x55}
	reply := bytes.Clone(request)
	reply[1] = 0
	for _, s := range []Segment{request, reply} {
		raw := b.Build(make([]byte, 1500), a.IP[3], false, s)
		if len(raw) != 29 || checksum(raw[:20], 0) != 0 || checksum(raw[20:], 0) != 0 {
			t.Fatal("invalid echo checksum")
		}
		slot, got := a.Parse(raw)
		if slot != b.IP[3] || got[1] != s[1] || !bytes.Equal(got[5:], s[5:]) {
			t.Fatal("echo mismatch")
		}
		if s.valid(true) {
			t.Fatal("broadcast ping accepted")
		}
	}
	for _, bad := range []Segment{{icmp, 8, 0}, {icmp, 5, 0, 0, 0, 0, 0, 0, 0}, {icmp, 8, 1, 0, 0, 0, 0, 0, 0}} {
		if bad.valid(false) {
			t.Fatal("non-echo packet accepted")
		}
	}
}

func FuzzRoomPacket(f *testing.F) {
	f.Add(b.Build(make([]byte, 1500), 2, false, Segment{icmp, 8, 0, 0, 0, 0, 0, 1, 2, 3}))
	f.Add([]byte{icmp, 0, 0, 0, 0, 0, 0, 1, 2})
	f.Add(b.Build(make([]byte, 1500), 2, false, seg(tcp, 40000, 32900, 12)))
	f.Add(b.Build(make([]byte, 1500), 2, true, seg(udp, 40000, 32900, 17)))
	f.Fuzz(func(t *testing.T, packet []byte) {
		if len(packet) > 1500 {
			return
		}
		_, s := a.Parse(bytes.Clone(packet))
		for _, segment := range []Segment{s, packet} {
			dst := b.Build(make([]byte, 1500), 2, false, segment)
			if dst == nil {
				continue
			}
			transport := checksum(dst[12:], uint32(dst[9])+uint32(len(dst)-20))
			if dst[9] == icmp {
				transport = checksum(dst[20:], 0)
			}
			if len(dst) > 1500 || checksum(dst[:20], 0) != 0 || transport != 0 {
				t.Fatal("bad checksum")
			}
		}
	})
}

func BenchmarkVirtualDatagram(bm *testing.B) {
	raw := b.Build(make([]byte, 1500), 2, false, seg(udp, 50000, 32900, 512))
	buf := make([]byte, len(raw))
	bm.ReportAllocs()
	for bm.Loop() {
		raw[19] = b.IP[3]
		_, s := a.Parse(raw)
		if b.Build(buf, 2, false, s) == nil {
			bm.Fatal("rebuild")
		}
	}
}

func TestSelectUnusedRoomSubnet(t *testing.T) {
	var routes Subnets
	for _, raw := range []string{"0.0.0.0/0", "::/0", "10.1.0.0/16", "10.0.254.0/23", "10.0.0.24/32", "10.0.1.128/25"} {
		routes.exclude(netip.MustParsePrefix(raw))
	}
	if n, err := routes.Pick(254); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if n, err := routes.Pick(40); err != nil || n != 40 {
		t.Fatal(n, err)
	}
	routes.exclude(netip.MustParsePrefix("10.0.0.0/8"))
	if _, err := routes.Pick(40); err == nil {
		t.Fatal("broad VPN route ignored")
	}
}
