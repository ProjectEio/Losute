package portmap

import (
	"bytes"
	"net/netip"
	"time"
)

func (l *Lease) pcpRequest(lifetime uint32) []byte {
	req := make([]byte, 60)
	req[0], req[1] = 2, 1
	be.PutUint32(req[4:], lifetime)
	ip := l.internal.Addr().As16()
	copy(req[8:], ip[:])
	copy(req[24:], l.nonce[:])
	req[36] = l.proto
	be.PutUint16(req[40:], l.internal.Port())
	if l.External.IsValid() {
		be.PutUint16(req[42:], l.External.Port())
		addr := l.External.Addr().As16()
		copy(req[44:], addr[:])
	}
	return req
}

func (l *Lease) parsePCP(res []byte, lifetime uint32) error {
	if len(res) < 60 || len(res) > 1100 || len(res)%4 != 0 || res[0] != 2 || res[1] != 129 || res[3] != 0 ||
		!bytes.Equal(res[24:36], l.nonce[:]) || res[36] != l.proto || be.Uint16(res[40:]) != l.internal.Port() {
		return errResponse
	}
	seconds := be.Uint32(res[4:])
	if (seconds == 0) != (lifetime == 0) {
		return errResponse
	}
	l.Lifetime = time.Duration(seconds) * time.Second
	if seconds > 0 {
		ip := netip.AddrFrom16([16]byte(res[44:60])).Unmap()
		l.External = netip.AddrPortFrom(ip, be.Uint16(res[42:]))
	}
	return nil
}

func (l *Lease) pmp(exchange func([]byte) ([]byte, error), lifetime uint32) error {
	var ip netip.Addr
	if lifetime > 0 {
		res, err := exchange([]byte{0, 0})
		if err != nil {
			return err
		}
		if len(res) != 12 || res[0] != 0 || be.Uint16(res[2:]) != 0 {
			return errResponse
		}
		ip = netip.AddrFrom4([4]byte(res[8:]))
	}
	req := make([]byte, 12)
	req[1] = 1
	if l.proto == 6 {
		req[1] = 2
	}
	be.PutUint16(req[4:], l.internal.Port())
	if lifetime > 0 {
		be.PutUint16(req[6:], l.External.Port())
	}
	be.PutUint32(req[8:], lifetime)
	res, err := exchange(req)
	if err != nil {
		return err
	}
	if len(res) != 16 || res[0] != 0 || be.Uint16(res[2:]) != 0 || be.Uint16(res[8:]) != l.internal.Port() {
		return errResponse
	}
	seconds := be.Uint32(res[12:])
	if (seconds == 0) != (lifetime == 0) {
		return errResponse
	}
	l.Lifetime = time.Duration(seconds) * time.Second
	if seconds > 0 {
		l.External = netip.AddrPortFrom(ip, be.Uint16(res[10:]))
	}
	return nil
}
