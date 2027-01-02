package direct

import (
	"net"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"losute/internal/traversal"
)

func pairedLoopback(t *testing.T) (*net.UDPConn, traversal.Offer) {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	ep := conn.LocalAddr().(*net.UDPAddr).AddrPort()
	return conn, traversal.Offer{Addr: ep.Addr(), Port: ep.Port(), Mode: traversal.Single}
}

func pairedPeer(t *testing.T, s, other *Session) (*peer, *path) {
	t.Helper()
	pair := s.derivePair(other.id, other.private.PublicKey().Bytes(), "punch-test")
	if pair == nil {
		t.Fatal("no pair key")
	}
	p := &peer{ctx: s.ctx, pair: pair, PeerView: PeerView{ID: other.id}}
	l := &path{plan: s.plan.Load(), local: offer{Generation: 1}, remote: offer{Generation: 1}, changed: make(notice, 1)}
	return p, l
}

func TestPunchEndpointKeepsVerifiedSocket(t *testing.T) {
	a, b := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	ca, ea := pairedLoopback(t)
	cb, eb := pairedLoopback(t)
	pa, la := pairedPeer(t, a, b)
	pb, lb := pairedPeer(t, b, a)
	result := make(chan punchResult, 1)
	go func() {
		res, _ := a.punchEndpoint(pa, la, 1, ca, eb, []byte("ab"), []byte("ba"), punchEndpointWindow, true)
		result <- res
	}()
	right, ok := b.punchEndpoint(pb, lb, 1, cb, ea, []byte("ba"), []byte("ab"), punchEndpointWindow, true)
	left := <-result
	if !ok || left.conn == nil || right.conn == nil || left.localType != "paired" || right.remoteType != "paired" {
		t.Fatal("paired exchange failed")
	}
	defer left.conn.Close()
	defer right.conn.Close()
	for _, pair := range [][2]*directUDPConn{{left.conn, right.conn}, {right.conn, left.conn}} {
		from, to := pair[0], pair[1]
		if _, err := from.Write([]byte("data")); err != nil {
			t.Fatal(err)
		}
		_ = to.conn.SetReadDeadline(time.Now().Add(time.Second))
		var buf [256]byte
		for {
			n, err := to.Read(buf[:])
			if err != nil {
				t.Fatal(err)
			}
			if string(buf[:n]) == "data" {
				break
			}
		}
	}
}

func TestPunchEndpointInterruptedByHandover(t *testing.T) {
	a, b := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	ca, _ := pairedLoopback(t)
	silent, eb := pairedLoopback(t)
	p, l := pairedPeer(t, a, b)
	result := make(chan bool, 1)
	go func() {
		_, ok := a.punchEndpoint(p, l, 1, ca, eb, []byte("ab"), []byte("ba"), 2*time.Second, true)
		result <- ok
	}()
	_ = silent.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	// Even a retransmission must use the observed socket.
	for range 2 {
		_, src, err := silent.ReadFromUDP(buf[:])
		if err != nil {
			t.Fatal(err)
		}
		if src.Port != ca.LocalAddr().(*net.UDPAddr).Port {
			t.Fatal("endpoint changed source port")
		}
	}
	a.installNetwork(a.plan.Load().Snapshot)
	select {
	case ok := <-result:
		if ok {
			t.Fatal("silent target claimed a path")
		}
	case <-time.After(time.Second):
		t.Fatal("endpoint ignored network cancellation")
	}
	if _, err := ca.WriteTo([]byte("closed"), silent.LocalAddr()); err == nil {
		t.Fatal("lost socket left open")
	}
}

func TestSingleSamplePhaseSkew(t *testing.T) {
	for _, swap := range []bool{false, true} {
		name := "first-scan"
		if swap {
			name = "swapped-scan"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				testSingleSamplePhaseSkew(t, swap)
			})
		})
	}
}

func TestSingleSampleOneWayLoss(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testSession(t, Options{Name: "a", LoopbackOnly: true})
		b := testSession(t, Options{Name: "b", LoopbackOnly: true})
		if a.id > b.id {
			a, b = b, a
		}
		w := newMultiWorld()
		defer w.close()
		ra := w.addRouter("192.0.2.1", "192.0.2.1", multiOpen, 1)
		rb := w.addRouter("192.0.2.2", "192.0.2.2", multiOpen, 2)
		// A receives probes but can never get confirmation. A partial
		// handshake must not move either boundary of the three-phase plan.
		w.delay = func(src, _ netip.Addr) time.Duration {
			if src == ra.pubIP {
				return -1
			}
			return 2 * time.Millisecond
		}
		a.opts.iceNet, b.opts.iceNet = &multiNetAdapter{router: ra}, &multiNetAdapter{router: rb}
		pa, la := pairedPeer(t, a, b)
		pb, lb := pairedPeer(t, b, a)
		oa := traversal.Offer{Addr: ra.pubIP, Port: 40000, Mode: traversal.Single}
		ob := traversal.Offer{Addr: rb.pubIP, Port: 40000, Mode: traversal.Single}
		start := time.Now()
		done := make(chan time.Duration, 1)
		go func() {
			b.runPunchPlan(pb, lb, 1, rb.listen(40000), oa, traversal.Plan(ob, oa, false))
			done <- time.Since(start)
		}()
		a.runPunchPlan(pa, la, 1, ra.listen(40000), ob, traversal.Plan(oa, ob, true))
		left, right := time.Since(start), <-done
		if left != 2700*time.Millisecond || right != left || la.ice.Punch.Strategy != traversal.Spray || lb.ice.Punch.Strategy != traversal.Scan {
			t.Fatalf("one-way loss skewed the plan: %v %v and %v %v", left, la.ice.Punch.Strategy, right, lb.ice.Punch.Strategy)
		}
		if len(ra.socks) != 0 || len(rb.socks) != 0 {
			t.Fatal("a failed phase left sockets open")
		}
	})
}

func TestKnownEndpointDoesNotChangeStrategy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := testSession(t, Options{Name: "a", LoopbackOnly: true})
		b := testSession(t, Options{Name: "b", LoopbackOnly: true})
		p, l := pairedPeer(t, a, b)
		w := newMultiWorld()
		defer w.close()
		r := w.addRouter("192.0.2.1", "192.0.2.1", multiOpen, 1)
		a.opts.iceNet = &multiNetAdapter{router: r}
		local := traversal.Offer{Addr: r.pubIP, Port: 40000, Mode: traversal.Stable}
		remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 41000, Mode: traversal.Stable}
		base := &scanTestSocket{multiSock: r.listen(0)}
		writes := 0
		base.onWrite = func(_ []byte, to *net.UDPAddr) {
			writes++
			if to.AddrPort() != remote.Endpoint() {
				t.Fatal("probed another port after a missed endpoint")
			}
		}
		start := time.Now()
		_, hit := a.runPunchPlan(p, l, 1, base, remote, traversal.Plan(local, remote, a.id < b.id))
		if hit || writes != 9 || l.ice.Punch.Strategy != traversal.Endpoint || time.Since(start) != 2100*time.Millisecond {
			t.Fatalf("unexpected endpoint plan: hit=%v writes=%d strategy=%q elapsed=%v", hit, writes, l.ice.Punch.Strategy, time.Since(start))
		}
		if r.nextLocal != 40001 || len(r.socks) != 0 {
			t.Fatal("opened or retained another socket")
		}
	})
}

func testSingleSamplePhaseSkew(t *testing.T, swap bool) {
	w := newMultiWorld()
	defer w.close()
	sym := w.addRouter("192.0.2.1", "10.0.0.1", multiSymRandom, 1)
	cone := w.addRouter("192.0.2.2", "10.0.0.2", multiPortRestricted, 2)
	sa, sb := sym.listen(0), cone.listen(0)
	oa := traversal.Offer{Addr: sym.pubIP, Port: 40000, Mode: traversal.Single}
	ob := traversal.Offer{Addr: cone.pubIP, Port: 43000, Mode: traversal.Single}
	cone.coneByLocal[sb.localPort], cone.coneByPub[ob.Port] = ob.Port, sb.localPort
	// Only the first predicted port maps back to the cone peer.
	key := symTuple{sa.localPort, ob.Endpoint()}
	sym.symByTuple[key], sym.symByPub[oa.Port+1] = oa.Port+1, key
	sym.symByPub[oa.Port] = symTuple{sa.localPort, netip.MustParseAddrPort("192.0.2.11:3478")}

	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	if (a.id < b.id) != swap {
		a, b = b, a
	}
	a.opts.iceNet, b.opts.iceNet = &multiNetAdapter{router: sym}, &multiNetAdapter{router: cone}
	pa, la := pairedPeer(t, a, b)
	pb, lb := pairedPeer(t, b, a)
	la.ice.Network, lb.ice.Network = "udp4", "udp4"
	start := time.Now()
	done := make(chan punchResult, 1)
	go func() {
		r, _ := b.runPunchPlan(pb, lb, 1, sb, oa, traversal.Plan(ob, oa, b.id < a.id))
		done <- r
	}()
	// B starts scanning while A still owns a reader from the previous phase.
	time.Sleep(400 * time.Millisecond)
	left, _ := a.runPunchPlan(pa, la, 1, sa, ob, traversal.Plan(oa, ob, a.id < b.id))
	right := <-done
	if left.conn == nil || right.conn == nil || la.ice.Punch.Strategy != traversal.Spray || lb.ice.Punch.Strategy != traversal.Scan {
		t.Fatalf("phase disagreement: %+v and %+v", la.ice, lb.ice)
	}
	defer left.conn.Close()
	defer right.conn.Close()
	t.Logf("bidirectional handshake after %v", time.Since(start))
}
