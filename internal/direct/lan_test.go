package direct

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
)

func TestDirectory254(t *testing.T) {
	h := directory.New("", nil)
	ids := [maxMembers]string{}
	used := [256]bool{}
	var all map[string]directory.Record
	for i := range ids {
		id := fmt.Sprintf("%016x", i)
		ids[i] = id
		all = h.Update(directory.Record{ID: id, Body: []byte("a"), Want: 254})
		seat := all[id].Slot
		if seat == 0 || seat == 255 || used[seat] || !all[id].Full {
			t.Fatal("conflicting lease", seat)
		}
		used[seat] = true
	}
	if h.Update(directory.Record{ID: "new", Body: []byte{1}}) != nil {
		t.Fatal("room overflow")
	}
	a, b, c := ids[0], ids[1], ids[2]
	cursor := all[ids[maxMembers-1]].Cursor
	send := directory.Record{ID: a, Seq: 2, Cursor: cursor, Mail: map[string][]byte{b: []byte("private")}}
	if len(h.Update(send)) != 1 {
		t.Fatal("unexpected reply to sender")
	}
	poll := func(id string) map[string]directory.Record {
		return h.Update(directory.Record{ID: id, Cursor: cursor})
	}
	if x := poll(c); len(x) != 1 || x[c].Full {
		t.Fatal("unrelated ICE update")
	}
	got := poll(b)
	if len(got) != 2 || string(got[a].Letter) != "private" {
		t.Fatal("missing addressed letter")
	}
	cursor = got[b].Cursor
	idle := directory.EncodeResponse(poll(b))
	if len(idle) > 32 {
		t.Fatalf("idle reply too large: %d bytes", len(idle))
	}
	h.Update(directory.Record{ID: b})
	if len(poll(b)) != 0 {
		t.Fatal("resurrected stale lease")
	}
	latest := h.Update(directory.Record{ID: b, Body: []byte("new"), Want: all[b].Slot})
	if latest[b].Slot != all[b].Slot || latest[a].Letter != nil {
		t.Fatal("dirty seat reuse")
	}
	t.Logf("254 members, idle reply %d bytes", len(idle))
}

func TestSwitchDatagrams(t *testing.T) {
	a := startNode(t, "", "A", true, ice.NetworkTypeUDP4)
	b := startNode(t, a.Status().Code, "B", true, ice.NetworkTypeUDP4)
	c := startNode(t, a.Status().Code, "C", true, ice.NetworkTypeUDP4)
	waitFor(t, func() bool {
		return a.remote(b).Plan.Primary != "" && a.remote(c).Plan.Primary != "" && c.remote(a).Plan.Primary != ""
	})
	addr := a.Status().LAN
	if !validMAC(addr.MAC) || b.remote(a).IP != addr.IP || b.remote(a).MAC != addr.MAC || addr.Subnet != c.Status().LAN.Subnet {
		t.Fatal("directory mismatch")
	}
	if err := a.SendMessage("0000000000000000", "stale selection"); err == nil {
		t.Fatal("stale lease")
	}
	if err := a.SendMessage(c.id, "only C"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(c.Status().Messages) == 1 })
	if a.SendMessage(c.Status().LAN.IP, "bad") == nil || len(b.Status().Messages) > 0 || a.Status().LAN.Unknown != 2 {
		t.Fatal("flooded unicast")
	}
	checkDatagram(t, a, c, []byte{37})
	for _, limited := range []bool{false, true} {
		want := a.datagram(c, true, bytes.Repeat([]byte{6}, maxUDP))
		pkt := bytes.Clone(want)
		if limited {
			// A limited broadcast is delivered as the room's directed broadcast.
			binary.BigEndian.PutUint32(pkt[16:20], 0xffffffff)
		}
		a.device.tx <- pkt
		b.expect(t, want)
		c.expect(t, want)
	}
	if v := a.Status().LAN; v.Unicast != 2 || v.Broadcasts != 2 || v.Copies != 4 {
		t.Fatal(v)
	}
}

func TestSparseRoom(t *testing.T) {
	var clients []testNode
	code := ""
	for i := range 9 {
		c := startWithOptions(t, code, Options{LoopbackOnly: true, Name: fmt.Sprint(i), Networks: []ice.NetworkType{ice.NetworkTypeUDP4}})
		if i == 0 {
			code = c.Status().Code
		}
		clients = append(clients, c)
	}
	leaf := clients[8]
	waitFor(t, func() bool {
		v := leaf.Status()
		if len(v.Peers) != 8 || v.Code != "" {
			return false
		}
		direct := 0
		for _, p := range v.Peers {
			if p.Plan.Primary != "" {
				direct++
			} else if p.ViaID == "" {
				return false
			}
		}
		if direct < 3 {
			return false
		}
		for _, c := range clients {
			if len(c.Status().Peers) != 8 {
				return false
			}
		}
		return true
	})
	n := 0
	for _, p := range leaf.Status().Peers {
		if p.OnDemand {
			n++
		}
	}
	if n != 5 {
		t.Fatalf("expected 5 dormant links, got %d", n)
	}
	if err := leaf.SendMessage("", "tree"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		for _, c := range clients {
			if len(c.Status().Messages) != 1 {
				return false
			}
		}
		return true
	})
	v := leaf.Status().LAN
	if v.Copies > 4 || v.Saved+v.Copies != 8 {
		t.Fatal("inefficient group", v)
	}
	dst := clients[7]
	if err := leaf.SendMessage(dst.id, "private"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(dst.Status().Messages) == 2 && leaf.remote(dst).Plan.Primary != "" })
	for _, c := range clients[:7] {
		if len(c.Status().Messages) != 1 {
			t.Fatal("unicast leaked")
		}
	}
	t.Logf("9 members, %d dormant, %d first-hop copies, %d saved", n, v.Copies, v.Saved)
}

func TestStormControl(t *testing.T) {
	s := Session{}
	p := &peer{PeerView: PeerView{ID: "A"}}
	s.peers = map[string]*peer{"A": p}
	now := time.Unix(0, 0)
	frame := func(n uint64) []byte { return append(binary.BigEndian.AppendUint64([]byte{groupDirect}, n), 1, 2) }
	first := frame(1)
	if got, _ := s.unpackGroup(p, first, now); got != p {
		t.Fatal("fresh packet")
	}
	if got, _ := s.unpackGroup(p, first, now); got != nil {
		t.Fatal("duplicate")
	}
	for i := 2; i <= 10000; i++ {
		s.unpackGroup(p, frame(uint64(i)), now)
	}
	if s.lan.view.Received != 12 || s.lan.view.Suppressed != 9989 {
		t.Fatal(s.lan.view)
	}
	if got, _ := s.unpackGroup(p, frame(10001), now.Add(time.Second)); got == nil {
		t.Fatal("rate recovery")
	}
	for n := range 43 {
		b := make([]byte, n)
		if n > 0 {
			b[0] = groupRequest
		}
		if got, _ := s.unpackGroup(p, b, now); got != nil {
			t.Fatal("truncated")
		}
	}
}
