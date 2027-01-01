package tcpopen

import (
	"encoding/binary"
	"net/netip"
	"sync/atomic"
)

const (
	tcpFlagFIN = 0x01
	tcpFlagSYN = 0x02
	tcpFlagRST = 0x04
	tcpFlagACK = 0x10

	// prePunchTTL traverses up to 4 local NAT layers (home router, mesh/smart
	// gateway, ONT, ISP CGNAT) and expires cleanly in the ISP backbone before
	// reaching the peer's NAT, preventing premature peer-side RSTs.
	prePunchTTL = 5
)

var synPacketID atomic.Uint32

func inetChecksum(data []byte) uint16 {
	var sum uint32
	n := len(data)
	for i := 0; i+1 < n; i += 2 {
		sum += uint32(binary.BigEndian.Uint16(data[i : i+2]))
	}
	if n%2 == 1 {
		sum += uint32(data[n-1]) << 8
	}
	for (sum >> 16) != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func parseTCPPacket(pkt []byte) (src, dst netip.AddrPort, flags uint8, ok bool) {
	if len(pkt) < 40 {
		return netip.AddrPort{}, netip.AddrPort{}, 0, false
	}
	switch pkt[0] >> 4 {
	case 4:
		if pkt[9] != 6 {
			return netip.AddrPort{}, netip.AddrPort{}, 0, false
		}
		ihl := int(pkt[0]&0x0f) * 4
		if ihl < 20 || len(pkt) < ihl+20 || binary.BigEndian.Uint16(pkt[6:8])&0x1fff != 0 {
			return netip.AddrPort{}, netip.AddrPort{}, 0, false
		}
		srcIP := netip.AddrFrom4([4]byte(pkt[12:16]))
		dstIP := netip.AddrFrom4([4]byte(pkt[16:20]))
		srcPort := binary.BigEndian.Uint16(pkt[ihl : ihl+2])
		dstPort := binary.BigEndian.Uint16(pkt[ihl+2 : ihl+4])
		return netip.AddrPortFrom(srcIP, srcPort), netip.AddrPortFrom(dstIP, dstPort), pkt[ihl+13], true
	case 6:
		if len(pkt) < 60 || pkt[6] != 6 {
			return netip.AddrPort{}, netip.AddrPort{}, 0, false
		}
		srcIP := netip.AddrFrom16([16]byte(pkt[8:24]))
		dstIP := netip.AddrFrom16([16]byte(pkt[24:40]))
		srcPort := binary.BigEndian.Uint16(pkt[40:42])
		dstPort := binary.BigEndian.Uint16(pkt[42:44])
		return netip.AddrPortFrom(srcIP, srcPort), netip.AddrPortFrom(dstIP, dstPort), pkt[53], true
	default:
		return netip.AddrPort{}, netip.AddrPort{}, 0, false
	}
}

// buildTCPSYN constructs a complete IPv4 or IPv6 TCP SYN packet with standard
// options (MSS, WScale, SACKPerm) and valid RFC 791/793 checksums for low-TTL
// NAT pinhole pre-heating.
func buildTCPSYN(src, dst netip.AddrPort, ttl uint8, seq uint32) []byte {
	srcIP, dstIP := src.Addr().Unmap(), dst.Addr().Unmap()
	if !src.IsValid() || !dst.IsValid() || srcIP.IsUnspecified() || dstIP.IsUnspecified() || srcIP.Is4() != dstIP.Is4() || ttl == 0 {
		return nil
	}
	const tcpLen = 32 // 20B header + 12B options (MSS + NOP + WScale + NOP + NOP + SACKPerm)
	if srcIP.Is4() {
		const ihl = 20
		pkt := make([]byte, ihl+tcpLen)
		pkt[0] = 0x45
		binary.BigEndian.PutUint16(pkt[2:4], uint16(len(pkt)))
		binary.BigEndian.PutUint16(pkt[4:6], uint16(synPacketID.Add(1)))
		binary.BigEndian.PutUint16(pkt[6:8], 0x4000) // DF
		pkt[8] = ttl
		pkt[9] = 6 // TCP
		s4, d4 := srcIP.As4(), dstIP.As4()
		copy(pkt[12:16], s4[:])
		copy(pkt[16:20], d4[:])
		binary.BigEndian.PutUint16(pkt[10:12], inetChecksum(pkt[:ihl]))

		fillTCPSYNHeader(pkt[ihl:], src.Port(), dst.Port(), seq, 1460)
		var pseudo [12 + tcpLen]byte
		copy(pseudo[0:4], s4[:])
		copy(pseudo[4:8], d4[:])
		pseudo[9] = 6
		binary.BigEndian.PutUint16(pseudo[10:12], tcpLen)
		copy(pseudo[12:], pkt[ihl:])
		binary.BigEndian.PutUint16(pkt[ihl+16:ihl+18], inetChecksum(pseudo[:]))
		return pkt
	}

	const ihl = 40
	pkt := make([]byte, ihl+tcpLen)
	pkt[0] = 0x60
	binary.BigEndian.PutUint16(pkt[4:6], tcpLen)
	pkt[6] = 6 // TCP
	pkt[7] = ttl
	s6, d6 := srcIP.As16(), dstIP.As16()
	copy(pkt[8:24], s6[:])
	copy(pkt[24:40], d6[:])

	fillTCPSYNHeader(pkt[ihl:], src.Port(), dst.Port(), seq, 1440)
	var pseudo [40 + tcpLen]byte
	copy(pseudo[0:16], s6[:])
	copy(pseudo[16:32], d6[:])
	binary.BigEndian.PutUint32(pseudo[32:36], tcpLen)
	pseudo[39] = 6
	copy(pseudo[40:], pkt[ihl:])
	binary.BigEndian.PutUint16(pkt[ihl+16:ihl+18], inetChecksum(pseudo[:]))
	return pkt
}

func fillTCPSYNHeader(tcp []byte, srcPort, dstPort uint16, seq uint32, mss uint16) {
	binary.BigEndian.PutUint16(tcp[0:2], srcPort)
	binary.BigEndian.PutUint16(tcp[2:4], dstPort)
	binary.BigEndian.PutUint32(tcp[4:8], seq)
	tcp[12] = (32 / 4) << 4 // 8 words = 32 bytes
	tcp[13] = tcpFlagSYN
	binary.BigEndian.PutUint16(tcp[14:16], 64240)
	// Options: MSS(4) + NOP(1) + WScale(3) + NOP(1) + NOP(1) + SACKPerm(2) = 12 bytes
	tcp[20], tcp[21] = 2, 4
	binary.BigEndian.PutUint16(tcp[22:24], mss)
	tcp[24] = 1
	tcp[25], tcp[26], tcp[27] = 3, 3, 7
	tcp[28], tcp[29] = 1, 1
	tcp[30], tcp[31] = 4, 2
}
