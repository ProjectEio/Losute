package direct

import (
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct/heartbeat"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func TestSilentUDP4ChecksRespectTrickledCandidates(t *testing.T) {
	cand, err := ice.NewCandidateServerReflexive(&ice.CandidateServerReflexiveConfig{
		Network: "udp", Address: "198.51.100.7", Port: 43210, Component: 1,
		RelAddr: "10.1.2.3", RelPort: 54321,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := pairChecks{punchEligible: true, feed: remoteFeed{accepted: []ice.Candidate{cand}}}
	start := time.Unix(100, 0)
	silent := ice.CandidatePairStats{State: ice.CandidatePairStateInProgress, RequestsSent: 7,
		FirstRequestTimestamp: start, LastRequestTimestamp: start.Add(firstInspection)}
	if !c.exhausted([]ice.CandidatePairStats{silent}) || c.exhausted(nil) {
		t.Fatal("unexpected silent checklist handling")
	}
	c.responseBudget = firstInspection
	if c.exhausted([]ice.CandidatePairStats{silent}) {
		t.Fatal("ignored peer delay")
	}
	c.responseBudget = time.Minute
	bounded := silent
	bounded.LastRequestTimestamp = start.Add(gatherBudget)
	if !c.exhausted([]ice.CandidatePairStats{bounded}) {
		t.Fatal("jitter extended the inspection beyond the gather budget")
	}
	c.responseBudget = 0
	late, inbound, reply := silent, silent, silent
	late.FirstRequestTimestamp = silent.LastRequestTimestamp.Add(-interval)
	inbound.RequestsReceived, reply.ResponsesReceived = 1, 1
	for _, active := range []ice.CandidatePairStats{
		late, inbound, reply,
		{State: ice.CandidatePairStateInProgress, RequestsSent: 6},
		{State: ice.CandidatePairStateInProgress, RequestsSent: 8, RequestsReceived: 1},
		{State: ice.CandidatePairStateInProgress, RequestsSent: 8, ResponsesReceived: 1},
		{State: ice.CandidatePairStateSucceeded, RequestsSent: 9},
		{State: ice.CandidatePairStateWaiting},
	} {
		if c.exhausted([]ice.CandidatePairStats{silent, active}) {
			t.Fatalf("aborted viable pair: %+v", active)
		}
	}
	c.punchEligible = false
	if c.exhausted([]ice.CandidatePairStats{silent}) {
		t.Fatal("affected other network types")
	}
}

func TestPunchedPortValidation(t *testing.T) {
	a, b := testSession(t, Options{Name: "a", LoopbackOnly: true}), testSession(t, Options{Name: "b", LoopbackOnly: true})
	pa, _ := pairedPeer(t, a, b)
	pb, _ := pairedPeer(t, b, a)
	socket, _ := pairedLoopback(t)
	old, _ := pairedLoopback(t)
	next, _ := pairedLoopback(t)
	addr := func(u *net.UDPConn) netip.AddrPort { return u.LocalAddr().(*net.UDPAddr).AddrPort() }
	c := newDirectUDPConn(socket, addr(old))
	tx, rx := []byte("a-b-1"), []byte("b-a-1")
	count := 0
	c.pair, c.rebind = pa.pair, portValidation{tx: tx, rx: rx, migrated: func() { count++ }}
	now := time.Now()
	plain := make([]byte, 9+wire.ReportSize)
	plain[0] = wire.Ping
	ping := pb.pair.Seal(nil, nil, plain, rx)
	c.validatePort(addr(next), []byte("noise"), now)
	c.validatePort(addr(next), pb.pair.Seal(nil, nil, plain, tx), now)
	c.validatePort(netip.MustParseAddrPort("127.0.0.2:12345"), ping, now)
	if c.rebind.candidate.IsValid() {
		t.Fatal("unverified address elicited a challenge")
	}
	c.retryBudget.Store(int64(3 * interval))
	c.validatePort(addr(next), ping, now)
	c.retryBudget.Store(int64(4 * interval))
	if c.rebind.retry != 3*interval {
		t.Fatal("changed retry budget of a pending challenge")
	}
	challenge := readProof(t, next, pb, tx)
	if c.remoteUA.Load().AddrPort() != addr(old) {
		t.Fatal("replayed ping changed port")
	}
	challenge[0] = wire.PathResponse
	reply := pb.pair.Seal(nil, nil, challenge, rx)
	c.validatePort(addr(old), reply, now)
	c.validatePort(addr(next), reply, now.Add(2*time.Second))
	c.validatePort(addr(next), ping, now.Add(2*time.Second))
	if c.rebind.retry != 4*interval {
		t.Fatal("new challenge ignored updated retry budget")
	}
	c.validatePort(addr(next), reply, now.Add(2*time.Second))
	if count != 0 {
		t.Fatal("wrong address, expired or stale response changed port")
	}
	remote := newDirectUDPConn(next, addr(socket))
	link := livePath{peer: pb, conn: remote, tx: rx}
	if err := link.handle(readProof(t, next, pb, tx)); err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Write([]byte("accepted")); err != nil {
		t.Fatal(err)
	}
	var buf [256]byte
	_ = socket.SetReadDeadline(time.Now().Add(time.Second))
	n, err := c.Read(buf[:])
	if err != nil || string(buf[:n]) != "accepted" || count != 1 {
		t.Fatal("did not migrate", err, count)
	}
	if _, err = c.Write([]byte("return")); err != nil {
		t.Fatal(err)
	}
	n, _, err = next.ReadFrom(buf[:])
	if err != nil || string(buf[:n]) != "return" {
		t.Fatal("writer did not adopt verified port", err)
	}
}

func readProof(t *testing.T, u *net.UDPConn, p *peer, aad []byte) []byte {
	t.Helper()
	_ = u.SetReadDeadline(time.Now().Add(time.Second))
	var buf [256]byte
	n, _, err := u.ReadFrom(buf[:])
	if err != nil {
		t.Fatal(err)
	}
	plain, err := p.pair.Open(nil, nil, buf[:n], aad)
	if err != nil || len(plain) != wire.PathProofSize || plain[0] != wire.PathChallenge {
		t.Fatal("invalid path challenge", err)
	}
	return plain
}

func TestPunchedGraceUsesStandby(t *testing.T) {
	var s Session
	s.opts.Networks = []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeUDP6}
	first := route.Sample{Name: "udp4", Up: true, RTT: 20}
	p := &peer{paths: map[string]*path{"udp4": {sample: first}, "udp6": {sample: route.Sample{Name: "udp6", Up: true, RTT: 22}}}}
	p.paths["udp4"].ice.SetupMS = retryBase.Milliseconds()
	start := time.Now()
	l := livePath{room: &s, peer: p, path: p.paths["udp4"], network: "udp4", conn: &directUDPConn{}, beats: heartbeat.New(start, first)}
	l.beats.Ping(start.Add(time.Second), false)
	if l.expired(start.Add(4*time.Second)) || p.Plan.Primary != "udp6" || p.Plan.Secondary != "" {
		t.Fatal("lost mapping or routed to silent path", p.Plan)
	}
	if !l.expired(start.Add(maxRetryDelay + interval)) {
		t.Fatal("silent socket was never released")
	}
	p.paths["udp4"].ice.SetupMS = maxRetryDelay.Milliseconds()
	if l.expired(start.Add(maxRetryDelay - interval)) {
		t.Fatal("ignored the cost of rebuilding a slow path")
	}
}
