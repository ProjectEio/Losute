package direct

import (
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

// Select distinct virtual MAC addresses that all request the same lease.
func collidingIdentities(key string, want byte) [6][32]byte {
	var ids [6][32]byte
	var lan switchboard
	n := 0
	for i := 1; n < len(ids); i++ {
		binary.BigEndian.PutUint64(ids[n][:], uint64(i))
		lan.view.MAC = roomMAC(key, ids[n])
		if lan.preferred() == want {
			n++
		}
	}
	return ids
}

// Leave two bridges between UDP-only and TCP-only groups. Bring in six
// members through three independent listeners without changing the subnet.
func TestMixedRoomRejoin(t *testing.T) {
	opts := func(i int) Options {
		o := Options{Name: fmt.Sprint(i), LoopbackOnly: true}
		switch i {
		case 4, 5, 10, 11:
			o.Networks = []ice.NetworkType{ice.NetworkTypeUDP4}
		case 6, 7, 12, 13:
			o.Networks = []ice.NetworkType{ice.NetworkTypeTCP4}
		}
		return o
	}
	first, err := Host(t.Context(), opts(0), tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	nodes := []*Session{first}
	code := first.Status().Code
	for i := 1; i < 10; i++ {
		n, err := Join(t.Context(), opts(i), code)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(n.Close)
		nodes = append(nodes, n)
	}
	waitFullRoom(t, nodes, false)
	live := nodes[2:8:8]
	ips := make(map[string]string)
	for _, s := range live {
		ips[s.id] = s.Status().LAN.IP
	}
	// Both initial links can terminate in the departing group.
	// Check when the remaining ICE graph can actually carry the room.
	since := time.Now()
	waitFor(t, func() bool {
		_, connected := independentLinks(live)
		return connected
	})
	t.Logf("surviving ICE graph connected %s after first reachability", time.Since(since))
	for _, i := range []int{0, 1, 8, 9} {
		nodes[i].cancel()
	}
	waitFullRoom(t, live, false)

	var codes [3]string
	for i := range codes {
		if err := live[i].Switch(tunnel.ProviderLocal); err != nil {
			t.Fatal(err)
		}
		codes[i] = live[i].Status().Code
	}
	var want byte = 1
	local := live[0]
	local.mu.Lock()
	for j := byte(0); j < 6; {
		slot := want + j
		if local.lan.bySlot[slot] != nil || local.lan.prefix[3] == slot {
			want, j = slot+1, 0
		} else {
			j++
		}
	}
	key := local.invite.secret
	local.mu.Unlock()
	ids := collidingIdentities(key, want)
	at := time.Now()
	var arrivals [6]*Session
	var errs [6]error
	var group sync.WaitGroup
	for i := range ids {
		group.Go(func() {
			o := opts(i + 10)
			o.Identity = ids[i]
			arrivals[i], errs[i] = Join(t.Context(), o, codes[i%len(codes)])
		})
	}
	group.Wait()
	for i, n := range arrivals {
		if errs[i] != nil {
			t.Error(errs[i])
			continue
		}
		t.Cleanup(n.Close)
		live = append(live, n)
	}
	if t.Failed() {
		t.FailNow()
	}
	waitFullRoom(t, live, false)
	for _, n := range live {
		n.CloseInvite()
	}
	checkAddressViews(t, live, ips)

	if err := arrivals[1].SendMessage("", "all invitations closed"); err != nil {
		t.Fatal(err)
	}
	for _, n := range live {
		waitFor(t, func() bool { return len(n.Status().Messages) == 1 })
	}
	if err := arrivals[0].SendMessage(arrivals[3].id, "udp to tcp"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(arrivals[3].Status().Messages) == 2 })
	for _, s := range live {
		if s != arrivals[0] && s != arrivals[3] && len(s.Status().Messages) != 1 {
			t.Fatal("private message misdelivered")
		}
	}
	t.Logf("4 departures, 3 inviters, 6 colliding MAC choices, 12 members and private delivery in %s", time.Since(at))
}

func checkAddressViews(t *testing.T, room []*Session, stable map[string]string) {
	t.Helper()
	check := func() bool {
		used := make(map[string]string, len(room))
		for _, s := range room {
			v := s.Status()
			if old := stable[v.ID]; old != "" && old != v.LAN.IP {
				t.Fatal("survivor moved", v.Name, old, v.LAN.IP)
			}
			used[v.LAN.IP] = v.ID
		}
		if len(used) != len(room) {
			return false
		}
		for _, s := range room {
			v := s.Status()
			if v.Code != "" || len(v.Peers) != len(room)-1 {
				return false
			}
			for _, p := range v.Peers {
				if used[p.IP] != p.ID {
					return false
				}
			}
		}
		return true
	}
	limit := time.Now().Add(5 * time.Second)
	for !check() {
		if time.Now().After(limit) {
			for _, s := range room {
				s.mu.Lock()
				view := map[string]byte{s.opts.Name: s.lan.prefix[3]}
				for _, p := range s.peers {
					view[p.Name] = p.slot
				}
				t.Log(s.opts.Name, view)
				s.mu.Unlock()
			}
			t.Fatal("inconsistent addresses")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
