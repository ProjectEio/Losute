package portmap

import (
	"context"
	"net"
	"net/netip"
	"testing"
	"time"
)

func TestGatewayLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name     string
		protocol Protocol
		proto    byte
	}{
		{name: "PCP", protocol: ProtocolPCP, proto: 17},
		{name: "NAT-PMP", protocol: ProtocolNATPMP, proto: 6},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Drive the real connected UDP transport against an ephemeral
			// loopback responder using the explicitly selected protocol.
			c, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			local := netip.MustParseAddrPort("127.0.0.1:52001")
			external := netip.MustParseAddrPort("203.0.113.7:53002")
			l := Lease{
				gateway:  c.LocalAddr().(*net.UDPAddr).AddrPort(),
				internal: local,
				proto:    tc.proto,
				protocol: tc.protocol,
				Method:   tc.name,
				nonce:    [12]byte{1, 2, 3},
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				var buf [1200]byte
				count := 0
				for {
					c.SetReadDeadline(time.Now().Add(2 * time.Second))
					n, src, err := c.ReadFromUDP(buf[:])
					if err != nil {
						t.Error(err)
						return
					}
					var res []byte
					switch {
					case tc.protocol == ProtocolNATPMP && n == 2:
						res = []byte{0, 128, 0, 0, 0, 0, 0, 1, 203, 0, 113, 7}
					case tc.protocol == ProtocolNATPMP && n == 12:
						if buf[1] != 2 || be.Uint16(buf[4:]) != local.Port() || (be.Uint16(buf[6:]) == external.Port()) != (count == 1) ||
							(be.Uint32(buf[8:]) == 0) != (count == 2) {
							t.Error("invalid NAT-PMP request")
							return
						}
						res = make([]byte, 16)
						res[1] = 130
						be.PutUint16(res[8:], local.Port())
						if count != 2 {
							be.PutUint16(res[10:], external.Port())
							be.PutUint32(res[12:], 80)
						}
						count++
					case tc.protocol == ProtocolPCP && n == 60:
						if buf[0] != 2 || buf[1] != 1 || buf[36] != 17 || be.Uint16(buf[40:]) != local.Port() ||
							[16]byte(buf[8:24]) != local.Addr().As16() || [12]byte(buf[24:36]) != l.nonce ||
							(be.Uint16(buf[42:]) == external.Port()) != (count > 0) || (be.Uint32(buf[4:]) == 0) != (count == 2) {
							t.Error("invalid PCP MAP request")
							return
						}
						res = buf[:60]
						res[1] = 129
						clear(res[8:24])
						if count != 2 {
							be.PutUint32(res[4:], 80)
						}
						be.PutUint16(res[42:], external.Port())
						address := external.Addr().As16()
						copy(res[44:], address[:])
						count++
					default:
						t.Error("unexpected request")
						return
					}
					if _, err := c.WriteToUDP(res, src); err != nil {
						t.Error(err)
						return
					}
					if count == 3 {
						return
					}
				}
			}()
			defer func() { <-done }()
			for range 2 {
				if err := l.Renew(t.Context()); err != nil || l.External != external || l.Lifetime != 80*time.Second || l.Method != tc.name {
					t.Fatalf("bad grant %v %v %v", l.External, l.Lifetime, err)
				}
			}
			if err := l.Close(); err != nil || l.Lifetime != 0 {
				t.Fatal(err)
			}
		})
	}
}

func TestLeaseValidation(t *testing.T) {
	l := Lease{internal: netip.MustParseAddrPort("192.168.0.100:30001"), proto: 17, protocol: ProtocolPCP}
	for _, offset := range []int{0, 1, 3, 24, 36, 40} {
		response := l.pcpRequest(120)
		response[1] = 129
		response[offset] ^= 1
		if err := l.parsePCP(response, 120); err == nil {
			t.Errorf("accepted changed field at %d", offset)
		}
	}
	if l.parsePCP([]byte{2, 129}, 120) == nil {
		t.Fatal("accepted short response")
	}
	for _, v := range []string{"127.0.0.1", "203.0.113.1", "::1", "0.0.0.0"} {
		gw := netip.MustParseAddr(v)
		target := Target{IP: gw, Local: l.internal.Addr(), Protocol: ProtocolPCP}
		if _, err := target.Open(context.Background(), l.internal, false); err == nil {
			t.Error("invalid gateway", gw)
		}
	}
	// Reject mismatched local interface address.
	mismatch := Target{IP: netip.MustParseAddr("192.168.0.1"), Local: netip.MustParseAddr("192.168.0.2"), Protocol: ProtocolPCP}
	if _, err := mismatch.Open(context.Background(), l.internal, false); err == nil {
		t.Fatal("accepted local address that does not match discovered gateway route")
	}
}
