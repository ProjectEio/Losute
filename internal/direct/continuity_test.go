package direct

import (
	"bytes"
	"image"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

func TestRoomOutlivesFirstMember(t *testing.T) {
	o := Options{Name: "first", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	first, err := Host(t.Context(), o, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	code := first.Status().Code
	join := func(name, code string) *Session {
		o.Name = name
		s, err := Join(t.Context(), o, code)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}
	b, c, d := join("B", code), join("C", code), join("D", code)
	all := []*Session{b, c, d}
	waitFor(t, func() bool {
		for _, s := range all {
			v := s.Status()
			if len(v.Peers) != 3 {
				return false
			}
			for _, p := range v.Peers {
				if p.Plan.Primary == "" {
					return false
				}
			}
		}
		return true
	})
	ips := map[*Session]string{}
	for _, s := range all {
		ips[s] = s.Status().LAN.IP
	}
	first.Close()
	if err := b.SendMessage(c.id, "during"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(c.Status().Messages) == 1 })

	waitFor(t, func() bool {
		for _, s := range all {
			v := s.Status()
			if len(v.Peers) != 2 || v.Warning != "" || v.Code != "" {
				return false
			}
		}
		return true
	})
	for _, s := range all {
		v := s.Status()
		if ips[s] != v.LAN.IP || s.inviteCtx != nil {
			t.Fatal("room identity changed or listener created")
		}
	}
	var photo bytes.Buffer
	if err := jpeg.Encode(&photo, image.NewGray(image.Rect(0, 0, 96, 96)), nil); err != nil {
		t.Fatal(err)
	}
	d.SetProfile("new name", photo.Bytes())
	waitFor(t, func() bool {
		for _, s := range []*Session{b, c} {
			found := false
			for _, p := range s.Status().Peers {
				if p.ID == d.id && p.Name == "new name" && bytes.Equal(s.PeerAvatar(d.id), photo.Bytes()) {
					found = true
				}
			}
			if !found {
				return false
			}
		}
		return true
	})
	// Opening a new invitation is explicit and local. The other sessions never use that URL.
	d.SetProfile("again", nil)
	waitFor(t, func() bool { return len(b.PeerAvatar(d.id)) == 0 && len(c.PeerAvatar(d.id)) == 0 })
	if err := c.Switch(tunnel.ProviderLocal); err != nil {
		t.Fatal(err)
	}
	if strings.Split(c.Status().Code, "#")[1] != strings.Split(code, "#")[1] {
		t.Fatal("room key changed")
	}
	next := join("new", c.Status().Code)
	waitFor(t, func() bool {
		for _, s := range []*Session{b, c, d, next} {
			v := s.Status()
			if len(v.Peers) != 3 {
				return false
			}
			for _, p := range v.Peers {
				if p.Plan.Primary == "" {
					return false
				}
			}
		}
		return true
	})
	c.Close()
	waitFor(t, func() bool { return len(b.Status().Peers) == 2 && len(next.Status().Peers) == 2 })
	if err := next.SendMessage(b.id, "second move"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) > 0 })
}
