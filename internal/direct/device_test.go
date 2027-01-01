package direct

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

type testDevice struct {
	ctx      context.Context
	tx, rx   chan []byte
	closed   chan struct{}
	endpoint vnet.Endpoint
}

func (d *testDevice) Read(b []byte) (int, error) {
	select {
	case raw := <-d.tx:
		return copy(b, raw), nil
	case <-d.ctx.Done():
		return 0, d.ctx.Err()
	}
}

func (d *testDevice) Write(b []byte) error {
	select {
	case d.rx <- bytes.Clone(b):
		return nil
	case <-d.ctx.Done():
		return d.ctx.Err()
	}
}

func (d *testDevice) SetIP(ip [4]byte) error { d.endpoint.IP = ip; return nil }
func (d *testDevice) Close()                 { close(d.closed) }

func attachDevice(opts *Options) *testDevice {
	d := &testDevice{tx: make(chan []byte, 128), rx: make(chan []byte, 128), closed: make(chan struct{})}
	opts.Access = System
	opts.OpenDevice = func(ctx context.Context, ep vnet.Endpoint, mtu int) (vnet.Device, error) {
		if mtu != roomMTU {
			return nil, errors.New("unexpected MTU")
		}
		d.ctx, d.endpoint = ctx, ep
		return d, nil
	}
	return d
}

const maxUDP = roomMTU - 28

func udpSegment(payload []byte) vnet.Segment {
	s := make(vnet.Segment, 9+len(payload))
	s[0] = 17
	binary.BigEndian.PutUint16(s[1:], 55123)
	binary.BigEndian.PutUint16(s[3:], 40123)
	binary.BigEndian.PutUint16(s[5:], uint16(len(s)-1))
	copy(s[9:], payload)
	return s
}

func TestVNetOverICE(t *testing.T) {
	a := startNode(t, "", "A", true)
	b := startNode(t, a.Status().Code, "B", true)
	waitFor(t, func() bool { return a.remote(b).Plan.Secondary != "" && b.remote(a).Plan.Secondary != "" })
	// A peer can send a well-framed message with a truncated transport header.
	// Reject it at the adapter and continue with a valid datagram on the same path.
	a.mu.Lock()
	err := a.send(a.peers[b.id], []byte{appSegment, 17, 0, 1})
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return b.Status().LAN.AdapterDrops == 1 })
	for _, pair := range [][2]testNode{{a, b}, {b, a}} {
		src, dst := pair[0], pair[1]
		for _, group := range []bool{false, true} {
			packet := src.datagram(dst, group, bytes.Repeat([]byte{8}, maxUDP))
			src.device.tx <- packet
			dst.expect(t, packet)
		}
		if src.Status().LAN.IP != netip.AddrFrom4(src.device.endpoint.IP).String() {
			t.Fatal("wrong IP")
		}
	}
	b.Close()
	select {
	case <-b.device.closed:
	default:
		t.Fatal("leaked adapter")
	}
}

func newEndpoint(id string, types ...ice.NetworkType) (*testDevice, Options) {
	opts := Options{Name: id, LoopbackOnly: true, Networks: types}
	d := attachDevice(&opts)
	return d, opts
}

func TestMultiplePortsViaRelay(t *testing.T) {
	helper, err := Host(t.Context(), Options{Name: "relay", LoopbackOnly: true}, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer helper.Close()
	client, clientOpts := newEndpoint("A", ice.NetworkTypeUDP4)
	server, serverOpts := newEndpoint("C", ice.NetworkTypeTCP4)
	a, err := Join(t.Context(), clientOpts, helper.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	c, err := Join(t.Context(), serverOpts, helper.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	via := func(s, other *Session) bool {
		for _, p := range s.Status().Peers {
			if p.ID == other.id {
				return p.ViaID == helper.id
			}
		}
		return false
	}
	waitFor(t, func() bool { return via(a, c) && via(c, a) })
	if v := a.Status(); v.LAN.Adapter != "Wintun" {
		t.Fatal(v.LAN)
	}
	exchange := func(src, dst *testDevice, segment vnet.Segment) {
		t.Helper()
		want := dst.endpoint.Build(make([]byte, roomMTU), src.endpoint.IP[3], false, segment)
		src.tx <- want
		select {
		case got := <-dst.rx:
			if !bytes.Equal(got, want) {
				t.Fatal("transport fields changed")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("dynamic port delivery timed out")
		}
	}
	packet := func(proto, flags byte, src, dst uint16, size int) vnet.Segment {
		b := make(vnet.Segment, size-vnet.SavedBytes)
		b[0] = proto
		binary.BigEndian.PutUint16(b[1:], src)
		binary.BigEndian.PutUint16(b[3:], dst)
		if proto == 17 {
			binary.BigEndian.PutUint16(b[5:], uint16(len(b)-1))
		} else {
			b[13], b[14] = 5<<4, flags
		}
		b[len(b)-1] = 0xad
		return b
	}
	// SYN, SYN+ACK, ACK, then full-size datagrams in both directions.
	exchange(client, server, packet(6, 2, 55001, 27123, 40))
	exchange(server, client, packet(6, 18, 27123, 55001, 40))
	exchange(client, server, packet(6, 16, 55001, 27123, 40))
	for _, proto := range []byte{17, 6} {
		exchange(client, server, packet(proto, 16, 55001, 27123, roomMTU))
		exchange(server, client, packet(proto, 16, 27123, 55001, roomMTU))
	}
	// An unsolicited service request in the other direction is equally
	// valid. No per-port opt-in or preceding client traffic is needed.
	exchange(server, client, packet(17, 0, 31232, 5432, 68))
	exchange(server, client, packet(6, 2, 44221, 2222, 40))
}

func TestDeviceFailureReleasesSlot(t *testing.T) {
	first, err := Host(t.Context(), Options{Name: "first", LoopbackOnly: true}, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	refusal := errors.New("adapter declined")
	o := Options{Name: "blocked", LoopbackOnly: true, Access: System,
		OpenDevice: func(context.Context, vnet.Endpoint, int) (vnet.Device, error) { return nil, refusal }}
	if s, err := Join(t.Context(), o, first.Status().Code); s != nil || !errors.Is(err, refusal) {
		t.Fatal("silent downgrade", err)
	}
	first.book.mu.Lock()
	remaining := len(first.book.records)
	first.book.mu.Unlock()
	if remaining != 1 {
		t.Fatalf("failed adapter kept its lease, %d records", remaining)
	}
	d, opts := newEndpoint("ready")
	s, err := Join(t.Context(), opts, first.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if d.endpoint.IP[3] == 0 {
		t.Fatal("no assigned address")
	}
}

func TestDeviceReassignsWithoutReopening(t *testing.T) {
	d, opts := newEndpoint("A")
	s, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.mu.Lock()
	seat := s.seat
	seat.Slot = seat.Slot%maxMembers + 1
	s.indexRoom(seat)
	s.mu.Unlock()
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lan.device.ep.IP[3] == seat.Slot
	})
	if d.endpoint.IP[3] != seat.Slot {
		t.Fatal("adapter IP did not follow membership")
	}
}
