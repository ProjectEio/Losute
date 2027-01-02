package direct

import (
	"bytes"
	"net"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
	"losute/internal/vnet"
	"losute/pkg/route"
	"losute/pkg/tunnel"
)

type testNode struct {
	*Session
	device *testDevice
}

func startNode(t *testing.T, code, name string, local bool, networks ...ice.NetworkType) testNode {
	t.Helper()
	return startWithOptions(t, code, Options{Name: name, LoopbackOnly: local, Networks: networks})
}

func startWithOptions(t *testing.T, code string, opts Options) testNode {
	t.Helper()
	device := attachDevice(&opts)
	var err error
	var s *Session
	if code == "" {
		s, err = Host(t.Context(), opts, tunnel.ProviderLocal)
	} else {
		s, err = Join(t.Context(), opts, code)
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return testNode{s, device}
}

func (g testNode) remote(other testNode) PeerView {
	for _, p := range g.Status().Peers {
		if p.ID == other.id {
			return p
		}
	}
	return PeerView{}
}

func (g testNode) endpoint() vnet.Endpoint {
	g.mu.Lock()
	defer g.mu.Unlock()
	return vnet.Endpoint{IP: g.lan.prefix}
}

func (g testNode) datagram(to testNode, group bool, data []byte) []byte {
	return to.endpoint().Build(make([]byte, roomMTU), g.endpoint().IP[3], group, udpSegment(data))
}

func (g testNode) expect(t *testing.T, packet []byte) {
	t.Helper()
	select {
	case got := <-g.device.rx:
		if len(packet) == 0 || !bytes.Equal(got, packet) {
			t.Fatalf("%s received unexpected IPv4 datagram, size %d/%d", g.id, len(got), len(packet))
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("%s missing IPv4 datagram", g.id)
	}
}

// Compare the entire IP datagram, including both addresses, ports and checksums.
func checkDatagram(t *testing.T, from, to testNode, data []byte) {
	t.Helper()
	packet := from.datagram(to, false, data)
	from.device.tx <- packet
	to.expect(t, packet)
}

func TestFourConcurrentStreams(t *testing.T) {
	var all [4]testNode
	var code string
	for i := range all {
		all[i] = startNode(t, code, string(rune('A'+i)), true)
		if i == 0 {
			code = all[i].Status().Code
		}
	}
	waitFor(t, func() bool {
		for _, g := range all {
			v := g.Status()
			if len(v.Peers) != 3 {
				return false
			}
			for _, p := range v.Peers {
				if p.Plan.Secondary == "" || p.ViaID != "" {
					return false
				}
			}
		}
		return true
	})
	const rounds = 24
	sizes := [...]int{1, 32, 319, 320, 777, maxUDP}
	data := func(i, j, n int) []byte {
		return bytes.Repeat([]byte{byte(n*7 + i*37 + j*51)}, sizes[n%len(sizes)])
	}
	// Prepare the complete IP frames before sending. Never infer a sender
	// from a received payload.
	var packets [4][4][rounds][]byte
	for i, g := range all {
		for j, h := range all {
			if i != j {
				for n := range rounds {
					packets[i][j][n] = g.datagram(h, false, data(i, j, n))
				}
			}
		}
	}
	start := make(chan struct{})
	var group sync.WaitGroup
	for i, g := range all {
		group.Add(2)
		go func() {
			defer group.Done()
			<-start
			for n := range rounds {
				for j := range all {
					if i == j {
						continue
					}
					g.device.tx <- packets[i][j][n]
				}
				time.Sleep(30 * time.Millisecond)
			}
		}()
		go func() {
			defer group.Done()
			expected := map[string]bool{}
			for j := range all {
				if i == j {
					continue
				}
				for n := range rounds {
					expected[string(packets[j][i][n])] = true
				}
			}
			<-start
			deadline := time.After(5 * time.Second)
			for len(expected) > 0 {
				select {
				case packet := <-g.device.rx:
					if !expected[string(packet)] {
						t.Errorf("%s unexpected or duplicate IP packet, size=%d", g.id, len(packet))
						return
					}
					delete(expected, string(packet))
				case <-deadline:
					t.Errorf("%s missing %d packets", g.id, len(expected))
					return
				}
			}
			select {
			case <-g.device.rx:
				t.Errorf("%s late duplicate", g.id)
			case <-time.After(180 * time.Millisecond):
			}
		}()
	}
	close(start)
	group.Wait()
	for _, g := range all {
		for _, p := range g.Status().Peers {
			if p.Received != rounds || p.Sent != rounds {
				t.Errorf("%s <-> %s sent=%d received=%d", g.opts.Name, p.Name, p.Sent, p.Received)
			}
		}
	}
	t.Logf("12 directed streams, %d requests, sizes %v", rounds*12, sizes)
}

func TestTwoHelpersLeaveAndRejoin(t *testing.T) {
	a := startNode(t, "", "A", true, ice.NetworkTypeUDP4)
	code := a.Status().Code
	b := startNode(t, code, "B", true)
	c := startNode(t, code, "C", true)
	d := startNode(t, code, "D", true, ice.NetworkTypeTCP4)
	ready := func(helper testNode) bool {
		return a.remote(helper).Plan.Primary == "udp4" && d.remote(helper).Plan.Primary == "tcp4" &&
			helper.remote(a).Plan.Primary == "udp4" && helper.remote(d).Plan.Primary == "tcp4"
	}
	// A new first hop can still point through the old helper downstream.
	via := func(helper testNode) bool {
		return slices.Equal(hopIDs(a.remote(d).Hops), []string{helper.id, d.id}) &&
			slices.Equal(hopIDs(d.remote(a).Hops), []string{helper.id, a.id})
	}
	waitFor(t, func() bool { return ready(b) && ready(c) && a.remote(d).ViaID != "" && d.remote(a).ViaID != "" })
	if a.remote(d).Plan.Primary != "" || d.remote(a).Plan.Primary != "" {
		t.Fatal("unexpected common transport")
	}
	if a.remote(d).ViaID == c.id {
		b, c = c, b
	}
	checkDatagram(t, a, d, []byte("before"))
	oldIP := d.remote(a).IP
	b.Close()
	waitFor(t, func() bool { return via(c) })
	checkDatagram(t, a, d, bytes.Repeat([]byte{23}, maxUDP))
	checkDatagram(t, d, a, []byte("reverse"))
	// The replacement joins while the directory can still converge across
	// both transports. No member polls an old invitation after joining.
	waitFor(t, func() bool { return a.remote(b).ID == "" && d.remote(b).ID == "" })
	replacement := startNode(t, code, "E", true)
	waitFor(t, func() bool { return ready(replacement) })
	c.Close()
	waitFor(t, func() bool { return via(replacement) })
	checkDatagram(t, a, d, []byte("replacement"))
	if d.remote(a).IP != oldIP || d.remote(a).RelayedReceived != 3 || replacement.Status().Forwarded != 1 {
		t.Fatal("relay switch changed mapping or lost the original sender")
	}
	replacement.Close()
	waitFor(t, func() bool { return a.remote(d).ViaID == "" && d.remote(a).ViaID == "" })
	if err := a.SendMessage(d.id, "no relay"); err == nil {
		t.Fatal("accepted a packet without a direct path or helper")
	}

	// After a complete partition, explicitly rejoin through the inviter.
	// Both sides must then route to the new member, even with the same name.
	d.Close()
	bridge := startNode(t, code, "F", true)
	d = startNode(t, code, "D", true, ice.NetworkTypeTCP4)
	waitFor(t, func() bool { return via(bridge) })
	checkDatagram(t, a, d, []byte("rejoined"))
	checkDatagram(t, d, a, []byte("new sender"))
}

// Expose one locally bindable IPv6 unicast address to the candidate
// gatherer. The interface list is synthetic, sockets are OS sockets.
// This also works on a machine where an adapter is currently offline.
type localIPv6 struct {
	transport.Net
	iface *transport.Interface
}

func (n localIPv6) Interfaces() ([]*transport.Interface, error) {
	return []*transport.Interface{n.iface}, nil
}
func localIPv6Adapter(t *testing.T) localIPv6 {
	t.Helper()
	sockets, err := stdnet.NewNet()
	if err != nil {
		t.Fatal(err)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		ip, _, err := net.ParseCIDR(addr.String())
		if err != nil || ip.To4() != nil || !ip.IsGlobalUnicast() {
			continue
		}
		u, err := net.ListenUDP("udp6", &net.UDPAddr{IP: ip})
		if err != nil {
			continue
		}
		u.Close()
		nic := transport.NewInterface(net.Interface{Index: 1, Name: "test6", Flags: net.FlagUp, MTU: 1500})
		nic.AddAddress(addr)
		for _, v4 := range addrs {
			host, _, e := net.ParseCIDR(v4.String())
			if e != nil || host.To4() == nil || !host.IsGlobalUnicast() {
				continue
			}
			sock, e := net.ListenUDP("udp4", &net.UDPAddr{IP: host})
			if e == nil {
				sock.Close()
				nic.AddAddress(v4)
				break
			}
		}
		return localIPv6{sockets, nic}
	}
	t.Skip("no bindable local IPv6 unicast address")
	return localIPv6{}
}

// Use only same-host candidates, local signaling and no STUN server. Pion
// excludes ::1 from gathering, so this test needs a real local IPv6 address.
func TestHostIPv6Transports(t *testing.T) {
	if os.Getenv("LOSUTE_TEST_IPV6") != "1" {
		t.Skip("set LOSUTE_TEST_IPV6=1 on a host with IPv6")
	}
	for _, n := range []ice.NetworkType{ice.NetworkTypeUDP6, ice.NetworkTypeTCP6} {
		t.Run(n.String(), func(t *testing.T) {
			opts := Options{Name: "A", Networks: []ice.NetworkType{n}, iceNet: localIPv6Adapter(t)}
			a := startWithOptions(t, "", opts)
			opts.Name = "B"
			b := startWithOptions(t, a.Status().Code, opts)
			waitFor(t, func() bool { return a.remote(b).Plan.Primary == n.String() && b.remote(a).Plan.Primary == n.String() })
			checkDatagram(t, a, b, bytes.Repeat([]byte{67}, maxUDP))
			checkDatagram(t, b, a, []byte("ipv6"))
		})
	}

	t.Run("mixed", func(t *testing.T) {
		nic := localIPv6Adapter(t)
		ips, err := nic.iface.Addrs()
		if err != nil || len(ips) < 2 {
			t.Skip("no bindable IPv4 and IPv6 pair")
		}
		a := startWithOptions(t, "", Options{Name: "A", Networks: []ice.NetworkType{ice.NetworkTypeUDP4}, iceNet: nic})
		code := a.Status().Code
		b := startWithOptions(t, code, Options{Name: "B", iceNet: nic})
		c := startWithOptions(t, code, Options{Name: "C", iceNet: nic})
		d := startWithOptions(t, code, Options{Name: "D", Networks: []ice.NetworkType{ice.NetworkTypeTCP6}, iceNet: nic})
		waitFor(t, func() bool {
			for _, p := range []PeerView{b.remote(c), c.remote(b)} {
				if len(p.Paths) != 4 {
					return false
				}
				for _, path := range p.Paths {
					if !path.Up || path.Stalled {
						return false
					}
				}
			}
			return a.remote(d).ViaID != "" && d.remote(a).ViaID != ""
		})
		checkDatagram(t, a, d, bytes.Repeat([]byte{3}, maxUDP))
		checkDatagram(t, d, a, bytes.Repeat([]byte{7}, maxUDP))
		if b.Status().Forwarded+c.Status().Forwarded != 2 {
			t.Fatal("missing cross-family forwarding")
		}
	})
}

// Apply a payload-only outage at a real loopback UDP socket. The TCP
// fallback, ICE checks and the normal heartbeat/report path remain live.
type impairedUDPNet struct {
	transport.Net
	outage atomic.Bool
	drops  atomic.Int64
}
type impairedUDPConn struct {
	transport.UDPConn
	link *impairedUDPNet
}

func (n *impairedUDPNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.ListenUDP(network, addr)
	if err != nil {
		return nil, err
	}
	return &impairedUDPConn{c, n}, nil
}
func (c *impairedUDPConn) WriteTo(b []byte, addr net.Addr) (int, error) {
	if len(b) > 240 && c.link.outage.Load() {
		c.link.drops.Add(1)
		return len(b), nil
	}
	return c.UDPConn.WriteTo(b, addr)
}

func TestLivePayloadBlackhole(t *testing.T) {
	testLivePayloadBlackhole(t, false)
}

func TestLivePersistentPayloadBlackhole(t *testing.T) {
	testLivePayloadBlackhole(t, true)
}

func testLivePayloadBlackhole(t *testing.T, persistent bool) {
	std, err := stdnet.NewNet()
	if err != nil {
		t.Fatal(err)
	}
	link := &impairedUDPNet{Net: std}
	a := startWithOptions(t, "", Options{Name: "A", LoopbackOnly: true, iceNet: link})
	b := startNode(t, a.Status().Code, "B", true)
	waitFor(t, func() bool {
		p := a.remote(b)
		return p.Plan.Primary == "udp4" && p.Plan.Secondary == "tcp4"
	})
	link.outage.Store(true)
	// Send the first datagram exactly once. A later retry cannot satisfy
	// this assertion if the standby missed the start of the outage.
	first := a.datagram(b, false, bytes.Repeat([]byte{4}, 850))
	start := time.Now()
	a.device.tx <- first
	b.expect(t, first)
	delivered := time.Since(start)
	packet := a.datagram(b, false, bytes.Repeat([]byte{5}, 850))
	// Send real IPv4 datagrams. On the first confirmed stall the selector
	// must stop using UDP even though the path's pongs are still arriving.
	for {
		a.device.tx <- packet
		time.Sleep(35 * time.Millisecond)
		p := a.remote(b)
		if route.NetworkOf(p.Plan.Primary) == "tcp4" && p.Paths[0].Up && p.Paths[0].Stalled {
			break
		}
		if time.Since(start) > 4*time.Second {
			t.Fatalf("no TCP fallback, UDP drops=%d paths=%+v", link.drops.Load(), p.Paths)
		}
	}
	if link.drops.Load() < 3 {
		t.Fatal("no real payload loss")
	}
	elapsed := time.Since(start)
	a.device.tx <- packet
	t.Logf("first IPv4 delivery %v, confirmed failover %v", delivered, elapsed)
	if err := a.SendMessage("", "via TCP"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) > 0 })
	if b.Status().Messages[0].Text != "via TCP" {
		t.Fatal("missing fallback message")
	}
	if persistent {
		// Remain beyond the original six-second retry boundary. Continued
		// full-size probe failures must not poison the small-ping baseline.
		before := link.drops.Load()
		time.Sleep(6400 * time.Millisecond)
		p := a.remote(b)
		if route.NetworkOf(p.Plan.Primary) != "tcp4" || !p.Paths[0].Stalled || link.drops.Load() < before+3 {
			t.Fatalf("premature retry during long outage, drops=%d paths=%+v", link.drops.Load()-before, p.Paths)
		}
	}
	start = time.Now()
	link.outage.Store(false)
	waitFor(t, func() bool {
		v := a.remote(b)
		// Either UDP socket may win after recovery. Require the original
		// blackholed socket to pass its own data-sized check as well.
		return route.NetworkOf(v.Plan.Primary) == "udp4" && v.Paths[0].Up && !v.Paths[0].Stalled
	})
	t.Logf("recovered primary %s", a.remote(b).Plan.Primary)
	if time.Since(start) > 4*time.Second {
		t.Fatal("missed the data-sized recovery probe")
	}
	t.Logf("UDP drops=%d failover=%v recovery=%v", link.drops.Load(), elapsed, time.Since(start))
	if err := a.SendMessage("", "after recovery"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) == 2 })
}
