package loopback

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"testing"
	"time"

	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"

	"losute/internal/vnet"
)

func checksum16(sum uint32, b []byte) uint16 {
	for i := 0; i+1 < len(b); i += 2 {
		sum += uint32(b[i])<<8 | uint32(b[i+1])
	}
	if len(b)%2 == 1 {
		sum += uint32(b[len(b)-1]) << 8
	}
	for sum > 0xffff {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}

func udpChecksum(src, dst [4]byte, udp []byte) uint16 {
	var sum uint32
	for i := 0; i < 4; i += 2 {
		sum += uint32(src[i])<<8 | uint32(src[i+1])
		sum += uint32(dst[i])<<8 | uint32(dst[i+1])
	}
	sum += 17 + uint32(len(udp))
	return checksum16(sum, udp)
}

// udpPacket builds a raw IPv4/UDP datagram with valid header checksums.
func udpPacket(src, dst [4]byte, srcPort, dstPort uint16, payload []byte) []byte {
	pkt := make([]byte, 20+8+len(payload))
	ip := pkt[:20]
	ip[0] = 0x45
	binary.BigEndian.PutUint16(ip[2:], uint16(len(pkt)))
	ip[8] = 64
	ip[9] = 17
	copy(ip[12:16], src[:])
	copy(ip[16:20], dst[:])
	binary.BigEndian.PutUint16(ip[10:], checksum16(0, ip))
	udp := pkt[20:]
	binary.BigEndian.PutUint16(udp[0:], srcPort)
	binary.BigEndian.PutUint16(udp[2:], dstPort)
	binary.BigEndian.PutUint16(udp[4:], uint16(len(udp)))
	copy(udp[8:], payload)
	binary.BigEndian.PutUint16(udp[6:], udpChecksum(src, dst, udp))
	return pkt
}

// The room reuses its output buffer immediately after Write returns, so the
// queued datagram must not share memory with the caller's slice.
func TestDeviceWriteDoesNotAlias(t *testing.T) {
	dev, err := Open(t.Context(), vnet.Endpoint{IP: [4]byte{10, 0, 5, 1}}, 1500)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*Device)
	local := netip.AddrFrom4([4]byte{10, 0, 5, 1})
	remote := tcpip.FullAddress{NIC: 1, Addr: netip.AddrFrom4([4]byte{10, 0, 5, 2}), Port: 40000}
	conn, err := gonet.DialUDP(d.net, &tcpip.FullAddress{NIC: 1, Addr: local, Port: 50000}, &remote, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	payload := []byte("original payload")
	pkt := udpPacket([4]byte{10, 0, 5, 2}, [4]byte{10, 0, 5, 1}, 40000, 50000, payload)
	if err := d.Write(pkt); err != nil {
		t.Fatal(err)
	}
	clear(pkt[28:])
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, 1500)
	n, err := conn.Read(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got[:n], payload) {
		t.Fatalf("queued payload = %q, want %q", got[:n], payload)
	}
}

func TestDeviceTCPOptions(t *testing.T) {
	dev, err := Open(t.Context(), vnet.Endpoint{IP: [4]byte{10, 0, 5, 1}}, 1500)
	if err != nil {
		t.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*Device)
	var delayedACK tcpip.TCPDelayedACKEnabled
	if err := d.net.TransportProtocolOption(tcp.ProtocolNumber, &delayedACK); err != nil {
		t.Fatal(err)
	}
	if delayedACK {
		t.Fatal("delayed ACK is still enabled")
	}
	var cc tcpip.CongestionControlOption
	if err := d.net.TransportProtocolOption(tcp.ProtocolNumber, &cc); err != nil {
		t.Fatal(err)
	}
	if cc != "cubic" {
		t.Fatalf("congestion control = %q, want cubic", cc)
	}
}

func BenchmarkDeviceWrite(b *testing.B) {
	dev, err := Open(b.Context(), vnet.Endpoint{IP: [4]byte{10, 0, 5, 1}}, 1500)
	if err != nil {
		b.Fatal(err)
	}
	defer dev.Close()
	d := dev.(*Device)
	local := tcpip.FullAddress{NIC: 1, Addr: netip.AddrFrom4([4]byte{10, 0, 5, 1}), Port: 50000}
	remote := tcpip.FullAddress{NIC: 1, Addr: netip.AddrFrom4([4]byte{10, 0, 5, 2}), Port: 40000}
	conn, err := gonet.DialUDP(d.net, &local, &remote, ipv4.ProtocolNumber)
	if err != nil {
		b.Fatal(err)
	}
	defer conn.Close()
	pkt := udpPacket([4]byte{10, 0, 5, 2}, [4]byte{10, 0, 5, 1}, 40000, 50000, make([]byte, 1200))
	b.ReportAllocs()
	b.SetBytes(int64(len(pkt)))
	b.ResetTimer()
	for b.Loop() {
		if err := d.Write(pkt); err != nil {
			b.Fatal(err)
		}
	}
}
