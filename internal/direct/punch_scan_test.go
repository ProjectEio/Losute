package direct

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pion/transport/v5"
	"losute/internal/traversal"
)

// Exercise the real reader and handshake using only the in-memory network.
type scanTestSocket struct {
	*multiSock
	onWrite func([]byte, *net.UDPAddr)
}

func (c *scanTestSocket) WriteTo(b []byte, a net.Addr) (int, error) {
	c.onWrite(b, a.(*net.UDPAddr))
	return len(b), nil
}

func TestPunchedScanCycle(t *testing.T) {
	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	for _, tc := range []struct {
		name    string
		targets int
		budget  time.Duration
	}{
		{"full", punchScanTargets, punchScanWindow},
		{"half", punchHalfTargets, punchHalfWindow},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l := pairedPeer(t, a, b)
				p.ctx = t.Context()
				remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 40000, Mode: traversal.Variable}
				var sent []uint16
				tx, rx := []byte("ab"), []byte("ba")
				sock := newMultiWorld().addRouter("192.0.2.1", "10.0.0.1", multiOpen, 1).listen(0)
				c := &scanTestSocket{multiSock: sock}
				start := time.Now()
				c.onWrite = func(_ []byte, to *net.UDPAddr) {
					if !to.IP.Equal(net.IP(remote.Addr.AsSlice())) {
						t.Fatal("changed destination host")
					}
					if len(sent) == tc.targets && time.Since(start) < tc.budget/2 {
						t.Fatal("retry began in the first half of the round")
					}
					sent = append(sent, uint16(to.Port))
				}
				if _, hit := a.runPunchScan(p, l, 1, c, remote, tx, rx, tc.targets, tc.budget, true); hit || time.Since(start) != tc.budget {
					t.Fatal("silent peer changed the round deadline")
				}
				if len(sent) != 2*tc.targets || !slices.Equal(sent[:tc.targets], sent[tc.targets:]) {
					t.Fatalf("expected two identical passes of %d, got %d writes", tc.targets, len(sent))
				}
				if err := c.Close(); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestPunchedScanStopsBeforeRetry(t *testing.T) {
	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	for _, reason := range []string{"cancel", "new-generation"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l := pairedPeer(t, a, b)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				p.ctx = ctx
				remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 40000, Mode: traversal.Variable}
				sock := newMultiWorld().addRouter("192.0.2.1", "10.0.0.1", multiOpen, 1).listen(0)
				c := &scanTestSocket{multiSock: sock}
				writes := 0
				c.onWrite = func(_ []byte, _ *net.UDPAddr) {
					writes++
					if writes != punchScanTargets {
						return
					}
					if reason == "cancel" {
						cancel()
						return
					}
					l.remote.Generation++
					l.changed.send()
				}
				start := time.Now()
				_, hit := a.runPunchScan(p, l, 1, c, remote, []byte("ab"), []byte("ba"), punchScanTargets, punchScanWindow, false)
				if hit || writes != punchScanTargets || time.Since(start) >= punchScanWindow/2 || !sock.closed.Load() {
					t.Fatal("scan outlived the session or ICE generation")
				}
			})
		})
	}
}

func TestPunchedScanFirstPassLost(t *testing.T) {
	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	synctest.Test(t, func(t *testing.T) {
		p, l := pairedPeer(t, a, b)
		p.ctx = t.Context()
		remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 40000, Mode: traversal.Variable}
		tx, rx := []byte("ab"), []byte("ba")
		sock := newMultiWorld().addRouter("192.0.2.1", "10.0.0.1", multiOpen, 1).listen(0)
		c := &scanTestSocket{multiSock: sock}
		var probes, nominations int
		var selected int
		c.onWrite = func(b []byte, to *net.UDPAddr) {
			msg, err := p.pair.Open(nil, nil, b, tx)
			if err != nil {
				t.Fatal(err)
			}
			switch msg[0] {
			case punchProbe:
				if nominations > 0 {
					t.Fatal("continued probing after nomination")
				}
				probes++
				if probes == punchScanTargets/2 {
					selected = to.Port
					return
				}
				if selected == to.Port {
					sock.inbox <- multiPacket{sealPunch(p.pair, rx, punchAck, 0), to}
				}
			case punchNominate:
				if to.Port != selected {
					t.Fatal("wrong nominee")
				}
				nominations++
				if nominations == 2 {
					sock.inbox <- multiPacket{sealPunch(p.pair, rx, punchConfirm, binary.BigEndian.Uint64(msg[1:])), to}
				}
			}
		}
		result, hit := a.runPunchScan(p, l, 1, c, remote, tx, rx, punchScanTargets, punchScanWindow, false)
		if !hit || result.remoteType != "birthday" || nominations != 2 || probes <= punchScanTargets {
			t.Fatalf("first pass loss: hit=%v probes=%d nominations=%d", hit, probes, nominations)
		}
		_ = result.conn.Close()
	})
}

type sprayTestNet struct {
	transport.Net
	router *multiRouter
	onSend func(time.Time)
	limit  int32
	opened atomic.Int32
}

func (n *sprayTestNet) ListenUDP(string, *net.UDPAddr) (transport.UDPConn, error) {
	if n.limit > 0 && n.opened.Add(1) > n.limit {
		return nil, errors.New("socket limit reached")
	}
	return &scanTestSocket{
		multiSock: n.router.listen(0),
		onWrite:   func([]byte, *net.UDPAddr) { n.onSend(time.Now()) },
	}, nil
}

func TestPunchedSprayWaveScaling(t *testing.T) {
	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	for _, budget := range []time.Duration{punchScanWindow, punchHalfWindow} {
		t.Run(budget.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p, l := pairedPeer(t, a, b)
				p.ctx = t.Context()
				router := newMultiWorld().addRouter("192.0.2.1", "10.0.0.1", multiOpen, 1)
				var mu sync.Mutex
				var times []time.Time
				start := time.Now()
				record := func(at time.Time) {
					mu.Lock()
					times = append(times, at)
					mu.Unlock()
				}
				a.opts.iceNet = &sprayTestNet{router: router, onSend: record}
				base := &scanTestSocket{multiSock: router.listen(0), onWrite: func([]byte, *net.UDPAddr) { record(time.Now()) }}
				remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 40000, Mode: traversal.Stable}
				if _, hit := a.runPunchSpray(p, l, 1, base, remote, []byte("ab"), []byte("ba"), budget, false); hit || time.Since(start) != budget {
					t.Fatalf("unexpected spray exit: hit=%v elapsed=%v want=%v", hit, time.Since(start), budget)
				}
				// Base sends once immediately, then 255 new sockets open; all 256 send in waves 2 and 3.
				want := 3 * punchSpraySockets
				if len(times) != want {
					t.Fatalf("got %d probes, want %d", len(times), want)
				}
				wave1End := times[punchSpraySockets-1].Sub(start)
				wave2Start := times[punchSpraySockets].Sub(start)
				t.Logf("wave1 ended at %v, wave2 started at %v, gap=%v", wave1End, wave2Start, wave2Start-wave1End)
				if gap := wave2Start - wave1End; gap < 100*time.Millisecond {
					t.Fatalf("wave1 to wave2 gap too tight: wave1End=%v wave2Start=%v gap=%v", wave1End, wave2Start, gap)
				}
				lastWave := times[len(times)-1].Sub(start)
				if lastWave < budget/2 || lastWave >= budget {
					t.Fatalf("final spray wave did not cover second half: last=%v budget=%v", lastWave, budget)
				}
			})
		})
	}
}

func TestPunchedSprayContinuesWavesOnSocketLimit(t *testing.T) {
	a := testSession(t, Options{Name: "a", LoopbackOnly: true})
	b := testSession(t, Options{Name: "b", LoopbackOnly: true})
	synctest.Test(t, func(t *testing.T) {
		p, l := pairedPeer(t, a, b)
		p.ctx = t.Context()
		router := newMultiWorld().addRouter("192.0.2.1", "10.0.0.1", multiOpen, 1)
		var mu sync.Mutex
		var times []time.Time
		start := time.Now()
		record := func(at time.Time) {
			mu.Lock()
			times = append(times, at)
			mu.Unlock()
		}
		const maxExtra = 19
		a.opts.iceNet = &sprayTestNet{router: router, onSend: record, limit: maxExtra}
		base := &scanTestSocket{multiSock: router.listen(0), onWrite: func([]byte, *net.UDPAddr) { record(time.Now()) }}
		remote := traversal.Offer{Addr: netip.MustParseAddr("192.0.2.2"), Port: 40000, Mode: traversal.Stable}
		if _, hit := a.runPunchSpray(p, l, 1, base, remote, []byte("ab"), []byte("ba"), punchHalfWindow, false); hit || time.Since(start) != punchHalfWindow {
			t.Fatalf("unexpected spray exit: hit=%v elapsed=%v", hit, time.Since(start))
		}
		want := 3 * (1 + maxExtra)
		if len(times) != want {
			t.Fatalf("got %d probes after socket limit, want %d", len(times), want)
		}
		if lastWave := times[len(times)-1].Sub(start); lastWave < punchHalfWindow/2 {
			t.Fatalf("waves 2/3 did not fire after socket limit: last=%v", lastWave)
		}
	})
}
