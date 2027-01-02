// Package vnet transports TCP, UDP and ICMP echo between members of a
// room /24. The local node supplies both IPv4 addresses on every delivery.
package vnet

import (
	"encoding/binary"
	"net/netip"
)

const (
	ipHeader  = 20
	udpHeader = 8
	tcpHeader = 20
	icmp      = 1
	tcp       = 6
	udp       = 17

	// The protocol byte replaces the last octet of the IPv4 header.
	SavedBytes = ipHeader - 1
)

type Device interface {
	Read([]byte) (int, error)
	Write([]byte) error
	SetIP([4]byte) error
	Close()
}

type Endpoint struct {
	IP [4]byte
}

func (e Endpoint) Prefix() netip.Prefix { return netip.PrefixFrom(netip.AddrFrom4(e.IP), 24) }

// Segment is an IP protocol number followed by a complete transport segment.
// The original datagram is owned by the caller. Parse reuses its storage.
type Segment []byte

// TCP identifies an end-to-end, ACK-clocked stream in a parsed segment.
func (s Segment) TCP() bool { return len(s) >= 1+tcpHeader && s[0] == tcp }

// TCPPayload returns the byte range of a data segment. SYN, FIN and RST
// change the TCP sequence space or connection lifetime and are excluded.
func (s Segment) TCPPayload() (uint32, int) {
	if !s.TCP() || s[14]&7 != 0 {
		return 0, 0
	}
	h := int(s[13]>>4) * 4
	if h < tcpHeader || h >= len(s)-1 {
		return 0, 0
	}
	return binary.BigEndian.Uint32(s[5:]), len(s) - 1 - h
}

func (s Segment) valid(group bool) bool {
	if len(s) < 1+udpHeader {
		return false
	}
	// Only unicast echo requests and replies. Do not allow redirects,
	// arbitrary quoted datagrams or amplification via broadcast ping.
	if s[0] == icmp {
		return !group && (s[1] == 0 || s[1] == 8) && s[2] == 0
	}
	if binary.BigEndian.Uint16(s[1:]) == 0 || binary.BigEndian.Uint16(s[3:]) == 0 {
		return false
	}
	switch s[0] {
	case udp:
		return int(binary.BigEndian.Uint16(s[5:])) == len(s)-1
	case tcp:
		if group || len(s) < 1+tcpHeader {
			return false
		}
		header := int(s[13]>>4) * 4
		return header >= tcpHeader && header < len(s)
	default:
		return false
	}
}

// Only unfragmented, locally originated IPv4 packets for this room qualify.
// No forwarding, IP options, multicast or alternate source addresses.
func (e Endpoint) Parse(packet []byte) (byte, Segment) {
	if len(packet) < ipHeader || packet[0] != 0x45 || packet[8] == 0 {
		return 0, nil
	}
	if int(binary.BigEndian.Uint16(packet[2:])) != len(packet) || binary.BigEndian.Uint16(packet[6:])&0xbfff != 0 {
		return 0, nil
	}
	if [4]byte(packet[12:16]) != e.IP {
		return 0, nil
	}
	dst := [4]byte(packet[16:20])
	if dst != [4]byte{255, 255, 255, 255} && [3]byte(dst[:3]) != [3]byte(e.IP[:3]) {
		return 0, nil
	}
	if dst[3] == 0 || dst == e.IP {
		return 0, nil
	}
	s := Segment(packet[SavedBytes:])
	s[0] = packet[9]
	if !s.valid(dst[3] == 255) {
		return 0, nil
	}
	return dst[3], s
}

// Build uses a private output buffer so a peer cannot supply IP headers,
// stale checksums or any address outside its assigned room slot.
func (e Endpoint) Build(buf []byte, src byte, group bool, s Segment) []byte {
	n := SavedBytes + len(s)
	if n > len(buf) || src == 0 || src == 255 || src == e.IP[3] || !s.valid(group) {
		return nil
	}
	b := buf[:n]
	clear(b[:ipHeader])
	b[0], b[6], b[8], b[9] = 0x45, 0x40, 64, s[0]
	binary.BigEndian.PutUint16(b[2:], uint16(n))
	copy(b[12:16], e.IP[:])
	b[15] = src
	copy(b[16:20], e.IP[:])
	if group {
		b[19] = 255
	}
	binary.BigEndian.PutUint16(b[10:], checksum(b[:ipHeader], 0))
	copy(b[ipHeader:], s[1:])
	if s[0] == icmp {
		binary.BigEndian.PutUint16(b[ipHeader+2:], 0)
		binary.BigEndian.PutUint16(b[ipHeader+2:], checksum(b[ipHeader:], 0))
		return b
	}
	at := ipHeader + 6
	if s[0] == tcp {
		at = ipHeader + 16
	}
	binary.BigEndian.PutUint16(b[at:], 0)
	check := checksum(b[12:], uint32(s[0])+uint32(n-ipHeader))
	if check == 0 && s[0] == udp {
		check = 0xffff
	}
	binary.BigEndian.PutUint16(b[at:], check)
	return b
}

// Each 32-bit word contributes two 16-bit summands after end-around
// carry. An entire IPv4 datagram fits in the 64-bit accumulator.
func checksum(b []byte, initial uint32) uint16 {
	sum := uint64(initial)
	for len(b) >= 16 {
		sum += uint64(binary.BigEndian.Uint32(b)) + uint64(binary.BigEndian.Uint32(b[4:])) +
			uint64(binary.BigEndian.Uint32(b[8:])) + uint64(binary.BigEndian.Uint32(b[12:]))
		b = b[16:]
	}
	for len(b) >= 2 {
		sum += uint64(binary.BigEndian.Uint16(b))
		b = b[2:]
	}
	if len(b) > 0 {
		sum += uint64(b[0]) << 8
	}
	for sum > 0xffff {
		sum = sum&0xffff + sum>>16
	}
	return ^uint16(sum)
}
