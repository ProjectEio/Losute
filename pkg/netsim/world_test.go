package netsim

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"testing"
	"time"

	"losute/pkg/stun"
)

func virtualNetwork(t *testing.T) *World {
	t.Helper()
	w := NewWorld(LinkProfile{BaseDelay: time.Millisecond})
	t.Cleanup(w.Close)
	return w
}

func writeVirtual(t *testing.T, c *VirtualConn, dst net.Addr, b []byte) {
	t.Helper()
	if n, err := c.WriteTo(b, dst); err != nil || n != len(b) {
		t.Fatalf("write %d/%d: %v", n, len(b), err)
	}
}

func readVirtual(t *testing.T, c *VirtualConn, want []byte) net.Addr {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1500)
	n, src, err := c.ReadFrom(buf)
	if err != nil || !bytes.Equal(buf[:n], want) {
		t.Fatalf("got %d bytes, want %d: %v", n, len(want), err)
	}
	return src
}

func TestWriteToSnapshotsDestinationAndPayload(t *testing.T) {
	w := NewWorld(LinkProfile{BaseDelay: 20 * time.Millisecond})
	t.Cleanup(w.Close)
	open := func(ip string) *VirtualConn {
		return w.AddNode(NATConfig{Type: NATOpen, PublicIP: ip, LocalIP: ip, LocalPort: 5000})
	}
	src, dst := open("192.0.2.1"), open("192.0.2.2")
	addr := &net.UDPAddr{IP: net.IPv4(192, 0, 2, 2), Port: 5000}
	payload := []byte("first")
	writeVirtual(t, src, addr, payload)
	clear(addr.IP)
	addr.Port++
	clear(payload)
	readVirtual(t, dst, []byte("first"))
}

func waitNetwork(t *testing.T, w *World, done func(WorldStats) bool) {
	t.Helper()
	for end := time.Now().Add(time.Second); time.Now().Before(end); {
		if done(w.Stats()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("missing event", w.Stats())
}

func TestVirtualSTUNAndRebinding(t *testing.T) {
	w := virtualNetwork(t)
	stop := make(chan struct{})
	defer close(stop)
	servers := []string{"198.51.100.10", "198.51.100.20"}
	var srv []netip.AddrPort
	for _, ip := range servers {
		s := w.AddNode(NATConfig{Type: NATOpen, PublicIP: ip, LocalIP: ip, LocalPort: 3478})
		srv = append(srv, netip.MustParseAddrPort(s.LocalAddr().String()))
		go stun.ServeSTUN(s, stop)
	}
	for _, typ := range NATs {
		t.Run(string(typ), func(t *testing.T) {
			const public = "192.0.2.32"
			cfg := NATConfig{Type: typ, PublicIP: public, LocalIP: "10.0.0.1", LocalPort: 5000}
			want := "consistent"
			switch typ {
			case NATOpen:
				cfg.LocalIP = public
			case NATSymmetricSeq, NATSymmetricRandom:
				want = "variable-port"
			case NATRainbow:
				want = "rainbow"
			}
			conn := w.AddNode(cfg)
			defer conn.Close()
			observe := func() stun.Bindings {
				t.Helper()
				replies, err := stun.Observe(t.Context(), conn, srv, time.Second, false)
				if err != nil || len(replies.Bindings) != len(srv) {
					t.Fatalf("STUN round failed: %v, %v", replies, err)
				}
				return replies.Bindings
			}
			first := observe()
			view, latest := first.Analyze(srv, nil)
			if view.Mode != want || latest != first[srv[1]] || typ == NATSymmetricSeq && view.Delta != 1 {
				t.Fatal(view, latest)
			}
			if typ == NATOpen && latest.String() != conn.LocalAddr().String() {
				t.Fatal("open network translated the source")
			}
			if steady, _ := observe().Analyze(srv, first); steady.Changes != 0 {
				t.Fatal("mapping not stable", steady)
			}
			w.ForceNATRebind(public)
			changed, _ := observe().Analyze(srv, first)
			if (changed.Changes == 0) != (typ == NATOpen) {
				t.Fatal("bad rebind", changed)
			}
		})
	}
}

func TestMappingChangeBreaksOldRoute(t *testing.T) {
	w := virtualNetwork(t)
	a := w.AddNode(NATConfig{Type: NATPortRestrictedCone, PublicIP: "192.0.2.1", LocalIP: "10.0.0.1", LocalPort: 5000})
	b := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.2", LocalIP: "192.0.2.2", LocalPort: 5001})
	data := []byte("data")
	writeVirtual(t, a, b.LocalAddr(), data)
	old := readVirtual(t, b, data)
	writeVirtual(t, b, old, data)
	readVirtual(t, a, data)
	w.ForceNATRebind("192.0.2.1")
	writeVirtual(t, b, old, data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByNAT == 1 })
	writeVirtual(t, a, b.LocalAddr(), data)
	fresh := readVirtual(t, b, data)
	if fresh.String() == old.String() {
		t.Fatal("port unchanged")
	}
	writeVirtual(t, b, fresh, data)
	readVirtual(t, a, data)
	w.SetNodeDown("192.0.2.1", true)
	writeVirtual(t, a, b.LocalAddr(), data)
	w.SetNodeDown("192.0.2.1", false)
	writeVirtual(t, a, b.LocalAddr(), data)
	readVirtual(t, b, data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.Delivered == 5 })
	if s := w.Stats(); s.Sent != 7 || s.Delivered != 5 || s.DroppedByLinkDown != 1 {
		t.Fatal(s)
	}
}

func TestVirtualIPv6TransportIsolation(t *testing.T) {
	w := virtualNetwork(t)
	cfg := NATConfig{Type: NATOpen, PublicIP: "192.0.2.1", LocalIP: "10.0.0.1", LocalPort: 5600, IPv6Addr: "2001:db8::1", IPv6Firewall: true, EnableTCP: true}
	a := w.AddNode(cfg)
	cfg.PublicIP, cfg.IPv6Addr = "192.0.2.2", "2001:db8::2"
	b := w.AddNode(cfg)
	dst := func(c *VirtualConn, udp bool) net.Addr {
		if udp {
			return &net.UDPAddr{IP: c.router.pubIPv6, Port: 5600}
		}
		return &net.TCPAddr{IP: c.router.pubIPv6, Port: 5600}
	}
	data := []byte("v6")
	writeVirtual(t, a, dst(b, true), data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByNAT == 1 })
	writeVirtual(t, b, dst(a, true), data)
	readVirtual(t, a, data)
	writeVirtual(t, a, dst(b, false), data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByNAT+s.Delivered >= 3 })
	if s := w.Stats(); s.DroppedByNAT != 2 {
		t.Fatal("UDP punch unexpectedly enabled TCP", s)
	}
	writeVirtual(t, b, dst(a, false), data)
	if _, ok := readVirtual(t, a, data).(*net.TCPAddr); !ok {
		t.Fatal("TCP source type")
	}
	w.SetBidirectionalLink("192.0.2.1", "192.0.2.2", LinkProfile{BlockUDP: true})
	writeVirtual(t, a, dst(b, true), data)
	writeVirtual(t, a, dst(b, false), data)
	readVirtual(t, b, data)
	if w.Stats().DroppedByUDPBlock != 1 {
		t.Fatal(w.Stats())
	}
}

func TestVirtualIPv6TCPDisabled(t *testing.T) {
	for _, disabled := range []string{"source", "destination"} {
		t.Run(disabled, func(t *testing.T) {
			w := virtualNetwork(t)
			a := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.1", LocalPort: 5600, IPv6Addr: "2001:db8::1", EnableTCP: disabled != "source"})
			b := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.2", LocalPort: 5600, IPv6Addr: "2001:db8::2", EnableTCP: disabled != "destination"})
			writeVirtual(t, a, &net.TCPAddr{IP: b.router.pubIPv6, Port: 5600}, []byte("test"))
			waitNetwork(t, w, func(s WorldStats) bool { return s.Sent == s.Delivered+s.DroppedByLinkDown+s.DroppedByNAT })
			if w.Stats().Delivered != 0 {
				t.Fatal("disabled TCP was delivered")
			}
		})
	}
}

func TestVirtualDropAccounting(t *testing.T) {
	w := virtualNetwork(t)
	const aIP, bIP = "192.0.2.1", "192.0.2.2"
	a := w.AddNode(NATConfig{Type: NATOpen, PublicIP: aIP, LocalIP: aIP, LocalPort: 5000})
	b := w.AddNode(NATConfig{Type: NATOpen, PublicIP: bIP, LocalIP: bIP, LocalPort: 5001})
	for _, p := range []LinkProfile{{Down: true}, {BlockUDP: true}, {RandomLoss: 1}, {BurstEnterProb: 1, BurstLossProb: 1}, {BandwidthBps: 1}, {PayloadBlackhole: true}, {OutagePeriod: time.Second, OutageLength: time.Second}} {
		w.SetLink(aIP, bIP, p)
		writeVirtual(t, a, b.LocalAddr(), make([]byte, 320))
	}
	s := w.Stats()
	if s.Sent != 7 || s.DroppedByNAT != 0 || s.DroppedByLinkDown != 2 || s.DroppedByUDPBlock != 1 || s.DroppedByLoss != 2 || s.DroppedByBurst != 1 || s.DroppedByCongest != 1 {
		t.Error("unaccounted drop", s)
	}
	w.SetLink(aIP, bIP, LinkProfile{DuplicateProb: 1})
	b.Close()
	writeVirtual(t, a, b.LocalAddr(), []byte("gone"))
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByReceiver+s.Delivered == 2 })
	if w.Stats().Delivered != 0 {
		t.Fatal("closed receiver counted as a delivery")
	}
}

func TestVirtualDeadlineChange(t *testing.T) {
	w := virtualNetwork(t)
	c := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.1", LocalIP: "192.0.2.1", LocalPort: 5000})
	done := make(chan error, 1)
	go func() { _, _, err := c.ReadFrom(make([]byte, 20)); done <- err }()
	time.Sleep(10 * time.Millisecond)
	c.SetDeadline(time.Now().Add(-time.Second))
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("read deadline: %v", err)
		}
	case <-time.After(250 * time.Millisecond):
		t.Error("blocked reader did not wake")
	}
	if _, err := c.WriteTo([]byte("late"), c.LocalAddr()); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Error("write deadline ignored", err)
	}
	c.SetDeadline(time.Time{})
	writeVirtual(t, c, c.LocalAddr(), []byte("again"))
	readVirtual(t, c, []byte("again"))
	c.Close()
	if _, err := c.WriteTo([]byte("late"), c.LocalAddr()); !errors.Is(err, net.ErrClosed) {
		t.Fatal(err)
	}
}

func TestVirtualIPv4ProtocolMapping(t *testing.T) {
	w := virtualNetwork(t)
	a := w.AddNode(NATConfig{Type: NATPortRestrictedCone, PublicIP: "192.0.2.1", LocalIP: "10.0.0.1", LocalPort: 5100, EnableTCP: true})
	b := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.2", LocalIP: "192.0.2.2", LocalPort: 5101, EnableTCP: true})
	data := []byte("echo")
	writeVirtual(t, a, b.LocalAddr(), data)
	udp := readVirtual(t, b, data).(*net.UDPAddr)
	writeVirtual(t, b, &net.TCPAddr{IP: udp.IP, Port: udp.Port}, data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByNAT == 1 })
	writeVirtual(t, a, &net.TCPAddr{IP: b.router.pubIP, Port: 5101}, data)
	tcp := readVirtual(t, b, data).(*net.TCPAddr)
	writeVirtual(t, b, tcp, data)
	readVirtual(t, a, data)
	w.ForceNATRebind("192.0.2.1")
	writeVirtual(t, b, tcp, data)
	writeVirtual(t, b, udp, data)
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByNAT == 3 })
}

func TestMappingExpiresAndRenews(t *testing.T) {
	dst := &net.UDPAddr{IP: net.ParseIP("198.51.100.12"), Port: 3478}
	for _, typ := range NATs[1:] {
		r := newNATRouter(NATConfig{Type: typ, PublicIP: "192.0.2.91", LocalIP: "10.0.0.1", LocalPort: 5100, MappingTTL: time.Minute}, 30)
		old, ok := r.translateOutbound(dst)
		if !ok || !r.filterInboundIP(dst, old.IP, old.Port) {
			t.Fatal("missing opening", typ)
		}
		mapping := r.coneMapping
		if mapping == nil {
			mapping = r.symByDst[endpoint(dst.IP, dst.Port)]
		}
		mapping.lastActive = time.Now().Add(-time.Hour)
		if r.filterInboundIP(dst, old.IP, old.Port) {
			t.Fatal("expired mapping", typ)
		}
		if len(r.symByDst) != 0 || len(r.symByPubEP) != 0 || len(r.allowed) != 0 {
			t.Fatal("expired mapping retained permissions or reverse index", typ)
		}
		current, ok := r.translateOutbound(dst)
		if !ok || old.String() == current.String() || !r.filterInboundIP(dst, current.IP, current.Port) {
			t.Fatal("could not renew", typ)
		}
	}
}

func TestSymmetricMappingWrapAndReuse(t *testing.T) {
	r := newNATRouter(NATConfig{Type: NATSymmetricSeq, PublicIP: "192.0.2.1", PortBase: 20000, PortDelta: 45000}, 4)
	first := &net.UDPAddr{IP: net.ParseIP("198.51.100.1"), Port: 4000}
	second := &net.UDPAddr{IP: first.IP.To4(), Port: 4001}
	old, ok := r.translateOutbound(first)
	if !ok {
		t.Fatal("missing first mapping")
	}
	next, ok := r.translateOutbound(second)
	if !ok || next.Port == old.Port || !r.filterInboundIP(first, old.IP, old.Port) || r.filterInboundIP(second, old.IP, old.Port) {
		t.Fatal("wrap displaced an active endpoint", old, next)
	}
	r.symByDst[endpoint(first.IP, first.Port)].lastActive = time.Now().Add(-time.Hour)
	third := &net.UDPAddr{IP: first.IP, Port: 4002}
	reused, ok := r.translateOutbound(third)
	if !ok || reused.Port != old.Port || r.filterInboundIP(first, reused.IP, reused.Port) {
		t.Fatal("expired port was not safely reused", reused)
	}
	if _, ok := r.translateOutbound(first); !ok || !r.filterInboundIP(third, reused.IP, reused.Port) {
		t.Fatal("reconnecting old remote erased a newer mapping")
	}
}

func TestVirtualReceiverOverflow(t *testing.T) {
	w := virtualNetwork(t)
	c := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.9", LocalIP: "192.0.2.9", LocalPort: 5000})
	for range cap(c.inbox) {
		if !c.enqueue(virtualPacket{}) {
			t.Fatal("early drop")
		}
	}
	writeVirtual(t, c, c.LocalAddr(), []byte("full"))
	waitNetwork(t, w, func(s WorldStats) bool { return s.DroppedByReceiver == 1 })
	if w.Stats().Delivered != 0 {
		t.Fatal("overflow counted as delivered")
	}
}

func TestVirtualDuplicateHasIndependentSource(t *testing.T) {
	w := NewWorld(LinkProfile{BaseDelay: time.Millisecond, DuplicateProb: 1})
	t.Cleanup(w.Close)
	src := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.1", LocalIP: "192.0.2.1", LocalPort: 45123})
	dst := w.AddNode(NATConfig{Type: NATOpen, PublicIP: "192.0.2.2", LocalIP: "192.0.2.2", LocalPort: 45123})
	data := []byte("snapshot")
	writeVirtual(t, src, dst.LocalAddr(), data)
	first := readVirtual(t, dst, data).(*net.UDPAddr)
	clear(first.IP)
	first.Port++
	second := readVirtual(t, dst, data)
	if second.String() != src.LocalAddr().String() {
		t.Fatal("reading the first packet changed its duplicate's source", second)
	}
}
