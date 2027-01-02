package direct

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/tcpopen"
	"losute/internal/traversal"
	"losute/pkg/stun"
)

func TestTCPStreamFrames(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	c := &tcpStream{Conn: b}
	_ = b.SetReadDeadline(time.Now().Add(2 * time.Second))
	// Fragment the first header and coalesce two subsequent messages.
	go func() {
		_, _ = a.Write([]byte{0})
		_, _ = a.Write([]byte{3, 1})
		_, _ = a.Write([]byte{2, 3, 0, 1, 4, 0, 2, 5, 6})
	}()
	for _, want := range [][]byte{{1, 2, 3}, {4}, {5, 6}} {
		var buf [8]byte
		n, err := c.Read(buf[:])
		if err != nil || !bytes.Equal(buf[:n], want) {
			t.Fatalf("got %v, %v, want %v", buf[:n], err, want)
		}
	}
	for _, n := range []int{0, maxTCPPacket + 1, 65535} {
		go func() { _, _ = a.Write(binary.BigEndian.AppendUint16(nil, uint16(n))) }()
		if _, err := c.Read(make([]byte, maxTCPPacket)); !errors.Is(err, errTCPFrame) {
			t.Fatalf("accepted invalid frame size %d", n)
		}
		if _, err := c.Write(make([]byte, n)); !errors.Is(err, errTCPFrame) {
			t.Fatalf("wrote invalid frame size %d", n)
		}
	}
	go func() { _, _ = a.Write([]byte{0, 3, 1}); a.Close() }()
	if _, err := c.Read(make([]byte, 8)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated frame: %v", err)
	}
}

func TestTCPProofRejectsMismatches(t *testing.T) {
	rooms := routedRoom(t, nil)
	alice, bob := rooms[0], rooms[1]
	key := alice.peers[bob.id].pair
	tx := tcpProofAAD("tcp4", 7, 0, alice.id, bob.id, "alice", "bob")
	rx := tcpProofAAD("tcp4", 7, 0, bob.id, alice.id, "bob", "alice")
	for name, wrong := range map[string]string{
		"phase":       tcpProofAAD("tcp4", 7, 1, alice.id, bob.id, "alice", "bob"),
		"generation":  tcpProofAAD("tcp4", 8, 0, alice.id, bob.id, "alice", "bob"),
		"family":      tcpProofAAD("tcp6", 7, 0, alice.id, bob.id, "alice", "bob"),
		"credentials": tcpProofAAD("tcp4", 7, 0, alice.id, bob.id, "alic", "ebob"),
		"direction":   rx,
		"identity":    tcpProofAAD("tcp4", 7, 0, rooms[2].id, bob.id, "alice", "bob"),
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			go func() {
				defer a.Close()
				_, _ = (&tcpStream{Conn: a}).Write(sealBinary(key, wrong, make([]byte, 16)))
			}()
			_, err := (&tcpStream{Conn: b}).authenticate(t.Context(), key, false, rx, tx)
			if !errors.Is(err, errTCPProof) {
				t.Fatalf("authentication: %v", err)
			}
		})
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := (&tcpStream{Conn: a}).authenticate(ctx, key, false, rx, tx); err == nil {
		t.Fatal("accepted cancelled authentication")
	}
}

func TestTCPProofRequiresFreshEcho(t *testing.T) {
	rooms := routedRoom(t, nil)
	key := rooms[0].peers[rooms[1].id].pair
	a, b := net.Pipe()
	defer b.Close()
	go func() {
		defer a.Close()
		c := &tcpStream{Conn: a}
		var buf [128]byte
		_, _ = c.Read(buf[:])
		_, _ = c.Write(sealBinary(key, "answer", make([]byte, 32)))
	}()
	_, err := (&tcpStream{Conn: b}).authenticate(t.Context(), key, true, "request", "answer")
	if !errors.Is(err, errTCPProof) {
		t.Fatalf("accepted stale challenge response: %v", err)
	}
}

func TestTCPOnlyAuthenticatedTransport(t *testing.T) {
	// No UDP sockets, relay, or other ICE candidates. Send real application
	// messages through the production verifier, live path and decoder in both directions.
	rooms := routedRoom(t, nil)
	a, b := rooms[0], rooms[1]
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	client, err := net.DialTimeout("tcp4", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	server, err := ln.AcceptTCP()
	if err != nil {
		client.Close()
		t.Fatal(err)
	}
	start := func(s, dst *Session, c *net.TCPConn) {
		s.opts.Networks = []ice.NetworkType{ice.NetworkTypeTCP4}
		p := s.peers[dst.id]
		p.ctx, p.cancel = context.WithCancel(s.ctx)
		t.Cleanup(p.cancel)
		l := &path{local: offer{Generation: 2, User: s.id}, remote: offer{Generation: 2, User: dst.id}, ice: ICEView{Network: "tcp4", Generation: 2}, changed: make(notice, 1)}
		p.paths = map[string]*path{"tcp4": l}
		s.workers.Go(func() {
			defer c.Close()
			verify, take := s.tcpVerifier(p, "tcp4", 2, 0, s.id, dst.id)
			if err := verify(p.ctx, c); err != nil {
				t.Errorf("verify TCP peer: %v", err)
				return
			}
			res := take(c, "so", "so")
			s.activatePath(p, l, ice.NetworkTypeTCP4, 2, time.Now(), res.stream, float64(res.rtt)/float64(time.Millisecond), res.localType, res.remoteType)
		})
	}
	start(a, b, client.(*net.TCPConn))
	start(b, a, server)
	for _, s := range []*Session{a, b} {
		dst := b
		if s == b {
			dst = a
		}
		p := s.peers[dst.id]
		waitFor(t, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			l := p.paths["tcp4"]
			return p.Plan.Primary == "tcp4" && p.ViaID == "" && l.ice.State == "connected" && l.ice.LocalType == "so" && l.ice.RemoteType == "so"
		})
		text := strings.Repeat(s.opts.Name, 960)
		s.mu.Lock()
		err := s.send(p, append([]byte{appText}, text...))
		s.mu.Unlock()
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			dst.mu.Lock()
			defer dst.mu.Unlock()
			return len(dst.messages) == 1 && dst.messages[0].Text == text && dst.messages[0].From == s.opts.Name
		})
	}
}

func TestTCPPublicEndpoints(t *testing.T) {
	for _, addr := range []string{"127.0.0.1:3000", "10.0.1.1:2000", "192.168.2.3:2000", "100.96.1.1:2000", "169.254.169.254:4000", "1.1.1.1:443", "[::1]:6000", "[::ffff:1.1.1.1]:5000", "[fc00::1]:5000", "[2001:db8::1]:5000", "[64:ff9b::a00:1]:5000"} {
		if publicTCP(netip.MustParseAddrPort(addr)) {
			t.Fatal("accepted", addr)
		}
	}
	if !publicTCP(netip.MustParseAddrPort("1.1.1.1:5000")) {
		t.Fatal("rejected public endpoint")
	}
	if publicTCP(netip.AddrPort{}) {
		t.Fatal("invalid endpoint accepted")
	}
	if tcpFailure(context.DeadlineExceeded) != "tcp-timeout" || tcpFailure(tcpopen.ErrRefused) != "tcp-refused" {
		t.Fatal("wrong connection diagnosis")
	}
}

func TestTCPOfferCapability(t *testing.T) {
	s, err := newSession(t.Context(), Options{Name: "A", TCPSTUN: []string{"stun:example.org:3478", "stun:example.org:3478"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if len(s.tcpServers) != 1 || !s.canOpenTCP(ice.NetworkTypeTCP4) || s.canOpenTCP(ice.NetworkTypeUDP4) {
		t.Fatal("wrong transport policy")
	}
	if err := ValidateNetwork(Options{TCPSTUN: []string{"turn:example.org:3478"}}); err == nil {
		t.Fatal("accepted TURN for TCP STUN")
	}
	for _, opts := range []Options{{Name: "A", LoopbackOnly: true, TCPSTUN: []string{"stun:example.org:3478"}}, {Name: "A"}} {
		other, err := newSession(t.Context(), opts)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		if other.canOpenTCP(ice.NetworkTypeTCP4) {
			t.Fatal("enabled external discovery in isolated session")
		}
	}
	c, err := mappedCandidate(ice.NetworkTypeTCP6, netip.MustParseAddrPort("[2606:4700:4700::1111]:34567"))
	if err != nil {
		t.Fatal(err)
	}
	if !s.allowed(c, ice.NetworkTypeTCP6) {
		t.Fatal("valid passive candidate rejected")
	}
	o := offer{User: "user", Password: strings.Repeat("x", 24), Generation: 1, Complete: true, OpenTCP: true, Candidates: []string{c.Marshal()}}
	if _, ok := decodeOffers(encodeOffers(map[string]offer{"udp4": o})); ok {
		t.Fatal("TCP capability carried by a UDP offer")
	}
	prev := o
	prev.Complete, prev.OpenTCP = false, false
	if o.advances(prev) {
		t.Fatal("capability changed in one ICE generation")
	}
	if tcp6Endpoint(o).Port() != 34567 {
		t.Fatal("lost TCP6 public endpoint")
	}
	prev = o
	o.Punch = traversal.Offer{Addr: netip.MustParseAddr("1.1.1.1"), Port: 3000, Mode: traversal.Single}
	offers, ok := decodeOffers(encodeOffers(map[string]offer{"tcp4": o}))
	if !ok || !offers["tcp4"].OpenTCP || !offers["tcp4"].advances(prev) || offers["tcp4"].Punch != o.Punch {
		t.Fatal("late offer failed to round-trip")
	}
}

func TestTCPDiscoveryReportsOnlyCurrentGeneration(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	s := testSession(t, Options{Name: "map", Networks: []ice.NetworkType{ice.NetworkTypeTCP4}, TCPSTUN: []string{"stun:" + ln.Addr().String()}})
	l := &path{plan: s.plan.Load(), changed: make(notice, 1), ice: ICEView{Network: "tcp4", Generation: 2},
		local: offer{Generation: 2, Complete: true}, remote: offer{Generation: 2, Complete: true}}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"tcp4": l}}
	_, l.ice.State = s.openTCP4(p, l, 2, "local", "remote")
	stale := traversal.Offer{Addr: netip.MustParseAddr("1.1.1.1"), Port: 3000, Mode: traversal.Variable, Delta: 2}
	if s.startPunchPhase(l, 1, stale, traversal.Scan) {
		t.Fatal("stale connection phase accepted")
	}
	s.setPunchError(l, 1, "wait-peer-timeout")
	space := viewSpace{ice: make([]ICEView, 1)}
	view := s.peerView(p, time.Now(), &space).ICE[0]
	if view.Generation != 2 || view.State != "tcp-no-map" || view.Punch.Error != "stun-error" {
		t.Fatalf("unexpected failed discovery: %+v", view)
	}
	body, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"TCPMapping", "Mode", `"Remote":{`, "Delta", "Strategy", "127.0.0.1", "1.1.1.1"} {
		if strings.Contains(string(body), field) {
			t.Fatalf("unexpected %q in %s", field, body)
		}
	}
}

func TestTCPExchangeRejectsStaleOrUnsafePeer(t *testing.T) {
	s := &Session{wake: make(notice, 1)}
	p := &peer{ctx: t.Context()}
	local := traversal.Offer{Addr: netip.MustParseAddr("1.1.1.1"), Port: 3000, Mode: traversal.Stable}
	exchange := func(l *path) (traversal.Offer, string) {
		_, remote, state := s.exchangePunch(p, l, 3, ice.NetworkTypeTCP4, local.Endpoint(), stun.MappingView{Mode: "consistent"})
		return remote, state
	}
	for _, other := range []traversal.Offer{
		local,
		{Addr: netip.MustParseAddr("100.71.1.1"), Port: 4567, Mode: traversal.Stable},
	} {
		l := &path{local: offer{Generation: 3}, remote: offer{Generation: 3, Punch: other}}
		if got, state := exchange(l); state != "tcp-no-peer" || got != other || l.ice.Punch.Error != "peer-invalid" ||
			l.ice.Punch.Remote.Mode != other.Mode.String() || l.ice.Punch.Strategy != "" {
			t.Fatalf("invalid endpoint diagnosis: %s %+v", state, l.ice.Punch)
		}
	}
	sym := traversal.Offer{Addr: netip.MustParseAddr("1.0.0.1"), Port: 3001, Mode: traversal.Variable, Delta: 1}
	lSym := &path{local: offer{Generation: 3}, remote: offer{Generation: 3, Punch: sym}}
	if got, state := exchange(lSym); state != "" || got != sym {
		t.Fatalf("rejected symmetric descriptor: got %+v state=%q", got, state)
	}
	l := &path{local: offer{Generation: 3}, remote: offer{Generation: 4}}
	if _, state := exchange(l); state != "restart" || l.local.Punch.Valid() {
		t.Fatal("published a stale endpoint")
	}
}

func TestTCPExchangeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Session{wake: make(notice, 1)}
		p := &peer{ctx: t.Context()}
		l := &path{local: offer{Generation: 3}, remote: offer{Generation: 3}, changed: make(notice, 1)}
		ep := netip.MustParseAddrPort("1.1.1.1:3000")
		_, remote, state := s.exchangePunch(p, l, 3, ice.NetworkTypeTCP4, ep, stun.MappingView{Mode: "consistent"})
		if state != "tcp-no-peer" || l.ice.Punch.Error != "wait-peer-timeout" || remote.Valid() || l.ice.Punch.Local.Mode != "stable" {
			t.Fatalf("timeout: %s %+v", state, l.ice.Punch)
		}
	})
}

func TestTCPSeqDiagonalIntersectionExhaustive(t *testing.T) {
	for _, delta := range []int{1, 2} {
		for oA := 1; oA <= 25; oA++ {
			for oB := 1; oB <= 25; oB++ {
				pA := traversal.Offer{Addr: netip.MustParseAddr("198.51.100.1"), Port: 30000, Mode: traversal.Variable, Delta: int16(delta)}
				pB := traversal.Offer{Addr: netip.MustParseAddr("198.51.100.2"), Port: 40000, Mode: traversal.Variable, Delta: int16(delta)}
				targetsA := buildTCPSeqTargets(pB, true)
				targetsB := buildTCPSeqTargets(pA, false)

				type pair struct{ src, dst uint16 }
				aMap := make(map[pair]bool, len(targetsA))
				nextA := int(pA.Port) + oA*delta
				for _, tA := range targetsA {
					aMap[pair{src: wrapDynamicPort(nextA), dst: tA.Port()}] = true
					nextA += delta
				}
				hit := false
				nextB := int(pB.Port) + oB*delta
				for _, tB := range targetsB {
					if aMap[pair{src: tB.Port(), dst: wrapDynamicPort(nextB)}] {
						hit = true
						break
					}
					nextB += delta
				}
				if !hit {
					t.Fatalf("TCP seq-diag missed for delta=%d oA=%d oB=%d", delta, oA, oB)
				}
			}
		}
	}
}

type tcpBatchReader struct {
	net.Conn
	data  *bytes.Reader
	reads int
}

func (r *tcpBatchReader) Read(dst []byte) (int, error) {
	r.reads++
	return r.data.Read(dst)
}

func TestTCPStreamCoalescedReads(t *testing.T) {
	var wire []byte
	for i := range 64 {
		wire = append(wire, 0, 1, byte(i))
	}
	wire = append(wire, 0)
	reader := &tcpBatchReader{data: bytes.NewReader(wire)}
	c := tcpStream{Conn: reader}
	var packet [maxTCPPacket]byte
	for i := range 64 {
		n, err := c.Read(packet[:])
		if n != 1 || err != nil || packet[0] != byte(i) {
			t.Fatal("unexpected frame", i, n, err)
		}
	}
	if reader.reads != 1 {
		t.Fatalf("64 coalesced frames required %d reads", reader.reads)
	}
	if _, err := c.Read(packet[:]); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal("truncated header", err)
	}
}
