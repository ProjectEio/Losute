package stun

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
)

// RFC 5389 STUN constants.
const (
	MagicCookie       uint32 = 0x2112A442
	HeaderSize               = 20
	BindingRequest    uint16 = 0x0001
	BindingResponse   uint16 = 0x0101
	AttrMappedAddress uint16 = 0x0001
	AttrXorMappedAddr uint16 = 0x0020
)

var (
	ErrNotSTUN     = errors.New("stun: not a valid STUN packet")
	ErrTxMismatch  = errors.New("stun: transaction ID mismatch")
	ErrNoMapped    = errors.New("stun: no mapped address attribute")
	ErrUnsupported = errors.New("stun: unsupported address family")
)

// NewTxID generates a random 12-byte RFC 5389 Transaction ID.
func NewTxID() [12]byte {
	var id [12]byte
	_, _ = rand.Read(id[:])
	return id
}

// IsSTUNPacket performs a fast check for RFC 5389 header & magic cookie.
func IsSTUNPacket(data []byte) bool {
	if len(data) < HeaderSize {
		return false
	}
	if data[0]&0xC0 != 0 {
		return false
	}
	return binary.BigEndian.Uint32(data[4:8]) == MagicCookie
}

func bindingPacket(kind uint16, tx [12]byte, length int) []byte {
	b := make([]byte, HeaderSize+length)
	binary.BigEndian.PutUint16(b, kind)
	binary.BigEndian.PutUint16(b[2:], uint16(length))
	binary.BigEndian.PutUint32(b[4:], MagicCookie)
	copy(b[8:], tx[:])
	return b
}

func BuildBindingRequest(tx [12]byte) []byte {
	return bindingPacket(BindingRequest, tx, 0)
}

// The cookie and transaction ID already form the 16-byte mask in the
// packet header. IPv4 uses its first four bytes. The transform is symmetric.
func xorAddress(ip net.IP, header []byte) {
	for i := range ip {
		ip[i] ^= header[4+i]
	}
}

func BuildBindingResponse(tx [12]byte, mapped *net.UDPAddr) ([]byte, error) {
	if mapped == nil || mapped.Port < 0 || mapped.Port > 65535 {
		return nil, ErrUnsupported
	}
	ip, family := mapped.IP.To4(), byte(1)
	if ip == nil {
		ip, family = mapped.IP.To16(), 2
	}
	if ip == nil {
		return nil, ErrUnsupported
	}
	b := bindingPacket(BindingResponse, tx, 8+len(ip))
	attr := b[HeaderSize:]
	binary.BigEndian.PutUint16(attr, AttrXorMappedAddr)
	binary.BigEndian.PutUint16(attr[2:], uint16(4+len(ip)))
	attr[5] = family
	binary.BigEndian.PutUint16(attr[6:], uint16(mapped.Port)^uint16(MagicCookie>>16))
	copy(attr[8:], ip)
	xorAddress(attr[8:], b)
	return b, nil
}

func bindingHeader(data []byte, kind uint16) ([12]byte, []byte, error) {
	var tx [12]byte
	if !IsSTUNPacket(data) || binary.BigEndian.Uint16(data) != kind {
		return tx, nil, ErrNotSTUN
	}
	n := int(binary.BigEndian.Uint16(data[2:]))
	if n%4 != 0 || HeaderSize+n > len(data) {
		return tx, nil, ErrNotSTUN
	}
	copy(tx[:], data[8:HeaderSize])
	return tx, data[HeaderSize : HeaderSize+n], nil
}

func ParseBindingRequest(data []byte) ([12]byte, error) {
	tx, _, err := bindingHeader(data, BindingRequest)
	return tx, err
}

func mappedAddress(kind uint16, val, header []byte) *net.UDPAddr {
	if (kind != AttrMappedAddress && kind != AttrXorMappedAddr) || len(val) < 4 {
		return nil
	}
	var size int
	switch val[1] {
	case 1:
		size = net.IPv4len
	case 2:
		size = net.IPv6len
	default:
		return nil
	}
	if len(val) != 4+size {
		return nil
	}
	port := binary.BigEndian.Uint16(val[2:])
	ip := make(net.IP, size)
	copy(ip, val[4:])
	if kind == AttrXorMappedAddr {
		port ^= uint16(MagicCookie >> 16)
		xorAddress(ip, header)
	}
	return &net.UDPAddr{IP: ip, Port: int(port)}
}

// ParseBindingResponse accepts both MAPPED-ADDRESS and XOR-MAPPED-ADDRESS.
func ParseBindingResponse(data []byte) ([12]byte, *net.UDPAddr, error) {
	tx, attrs, err := bindingHeader(data, BindingResponse)
	if err != nil {
		return tx, nil, err
	}
	for len(attrs) >= 4 {
		kind := binary.BigEndian.Uint16(attrs)
		n := int(binary.BigEndian.Uint16(attrs[2:]))
		padded := (n + 3) &^ 3
		attrs = attrs[4:]
		if padded > len(attrs) {
			return tx, nil, ErrNotSTUN
		}
		if addr := mappedAddress(kind, attrs[:n], data); addr != nil {
			return tx, addr, nil
		}
		attrs = attrs[padded:]
	}
	return tx, nil, ErrNoMapped
}
