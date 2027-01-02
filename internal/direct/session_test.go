package direct

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
	"losute/pkg/tunnel"
)

func TestSignalSnapshotsRemainIndependent(t *testing.T) {
	h := directory.New("", nil)
	h.Update(directory.Record{ID: "A", Body: []byte("a")})
	first := h.Update(directory.Record{ID: "B", Body: []byte("observer")})
	h.Update(directory.Record{ID: "A", Body: []byte("b")})
	next := h.Update(directory.Record{ID: "B", Cursor: first["B"].Cursor})
	for i := 2; i < maxMembers; i++ {
		id := fmt.Sprintf("node-%d", i)
		h.Update(directory.Record{ID: id, Body: []byte(id)})
	}
	if h.Update(directory.Record{ID: "overflow", Body: []byte("e")}) != nil {
		t.Fatal("room limit lost")
	}
	h.Update(directory.Record{ID: "A"})
	if len(first) != 2 || string(first["A"].Body) != "a" || len(next) != 2 || string(next["A"].Body) != "b" {
		t.Fatal("later heartbeats modified an in-flight response")
	}
}

func waitFor(t *testing.T, fn func() bool) {
	t.Helper()
	for limit := time.Now().Add(12 * time.Second); time.Now().Before(limit); {
		if fn() {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatal("timed out waiting for direct connection / delivery")
}
func TestFullMeshBroadcastAndFifthMember(t *testing.T) {
	o := Options{Name: "A", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	s, err := Host(t.Context(), o, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	all := []*Session{s}
	for i := 1; i < 4; i++ {
		o.Name = fmt.Sprint(i)
		other, err := Join(t.Context(), o, s.Status().Code)
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		all = append(all, other)
	}

	waitFor(t, func() bool {
		for _, x := range all {
			v := x.Status()
			if len(v.Peers) != 3 {
				return false
			}
			for _, p := range v.Peers {
				if p.Plan.Primary != "udp4" {
					return false
				}
			}
		}
		return true
	})
	for _, x := range all {
		if err := x.SendMessage("", x.opts.Name); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, func() bool {
		for _, x := range all {
			if len(x.Status().Messages) != 4 {
				return false
			}
		}
		return true
	})

	o.Name = "fifth"
	fifth, err := Join(t.Context(), o, s.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer fifth.Close()
	waitFor(t, func() bool { return len(fifth.Status().Peers) == 4 && len(s.Status().Peers) == 4 })
}

func TestDatagramOverTCP(t *testing.T) {
	a := startNode(t, "", "A", true, ice.NetworkTypeTCP4)
	b := startNode(t, a.Status().Code, "B", true, ice.NetworkTypeTCP4)
	waitFor(t, func() bool { return a.remote(b).Plan.Primary == "tcp4" })
	checkDatagram(t, a, b, []byte("over TCP"))
}

func TestRejectRelay(t *testing.T) {
	if _, err := newSession(context.Background(), Options{Name: "a", STUN: []string{"turn:localhost:3478"}}); err == nil {
		t.Fatal("TURN accepted")
	}
	if _, err := ParseInvitation("https://example.org#AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", false); err == nil {
		t.Fatal("unrecognized signaling host accepted")
	}
}

func TestDataSurvivesSignalingOutage(t *testing.T) {
	opts := Options{Name: "host", LoopbackOnly: true}
	host, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	opts.Name = "guest"
	participant, err := Join(t.Context(), opts, host.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer participant.Close()
	waitFor(t, func() bool {
		v := participant.Status()
		return len(v.Peers) == 1 && v.Peers[0].Plan.Secondary != ""
	})
	// Disable the actual invitation service. All subsequent work, including
	// a profile change, must stay on the existing ICE links.
	waitFor(t, func() bool { participant.mu.Lock(); defer participant.mu.Unlock(); return participant.book != nil })
	host.stopInvite()
	if err := participant.SendMessage("", "during outage"); err != nil {
		t.Fatal(err)
	}
	participant.SetProfile("after", nil)
	waitFor(t, func() bool { v := host.Status(); return len(v.Messages) == 1 && v.Peers[0].Name == "after" })
	// Trigger a real candidate exchange on a new UDP generation while
	// TCP is the only path and the bootstrap URL is offline.
	participant.mu.Lock()
	l := participant.peers[host.id].paths["udp4"]
	gen := l.local.Generation + 1
	l.remote = offer{Generation: gen}
	l.changed.send()
	participant.mu.Unlock()
	waitFor(t, func() bool {
		for _, s := range []*Session{host, participant} {
			v := s.Status()
			if len(v.Peers) != 1 || v.Peers[0].Plan.Secondary == "" {
				return false
			}
			for _, link := range v.Peers[0].ICE {
				if link.Network == "udp4" && (link.Generation < gen || link.State != "connected") {
					return false
				}
			}
		}
		return true
	})
	if participant.Status().Warning != "" {
		t.Fatal("unexpected dependency on invite")
	}
}
