package direct

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

// Opt in for socket-heavy runs. All ICE sockets stay on loopback. No STUN,
// gateway, Wintun or external signaling service is used.
func newScaleRoom(t *testing.T, count int) ([]*Session, time.Duration, bool) {
	t.Helper()
	if raw := os.Getenv("LOSUTE_ROOM_SIZE"); raw != "" {
		size, err := strconv.Atoi(raw)
		if err != nil || size < 10 || size > maxMembers {
			t.Fatal("invalid LOSUTE_ROOM_SIZE")
		}
		count = size
	}
	if count == 0 {
		t.Skip("set LOSUTE_ROOM_SIZE to an integer between 10 and 254")
	}
	var picture bytes.Buffer
	if os.Getenv("LOSUTE_ROOM_AVATARS") == "1" {
		img := image.NewGray(image.Rect(0, 0, 96, 96))
		for i := range img.Pix {
			img.Pix[i] = byte(i*31 + i/7)
		}
		if err := jpeg.Encode(&picture, img, &jpeg.Options{Quality: 80}); err != nil {
			t.Fatal(err)
		}
		t.Logf("encrypted profile fixture: %d bytes per node", picture.Len())
	}
	start := time.Now()
	sessions := make([]*Session, 0, count)
	var code string
	for i := range count {
		opts := Options{Name: fmt.Sprint(i), Avatar: picture.Bytes(), LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
		var s *Session
		var err error
		if i == 0 {
			s, err = Host(t.Context(), opts, tunnel.ProviderLocal)
		} else {
			s, err = Join(t.Context(), opts, code)
		}
		if err != nil {
			t.Fatal(i, err)
		}
		t.Cleanup(s.Close)
		if i == 0 {
			code = s.Status().Code
		}
		sessions = append(sessions, s)
	}
	photos := picture.Len() != 0
	waitFullRoom(t, sessions, photos)
	return sessions, time.Since(start), photos
}

func TestLargeRoom(t *testing.T) {
	sessions, setup, photos := newScaleRoom(t, 0)
	count := len(sessions)
	source := sessions[count-1]
	connectedAt := time.Now()
	if err := source.SendMessage("", "group"); err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		waitFor(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.messages) == 1 })
	}
	broadcast := time.Since(connectedAt)
	first := source.Status()
	if first.LAN.Copies > 4 || first.LAN.Copies+first.LAN.Saved != uint64(count-1) {
		t.Fatal(first.LAN)
	}
	direct := 0
	for _, s := range sessions {
		s.mu.Lock()
		for _, p := range s.peers {
			if p.Plan.Primary != "" {
				direct++
			}
		}
		s.mu.Unlock()
	}
	t.Logf("%d members, setup=%v, broadcast=%v, %d directed ICE links vs %d, first hop=%d, saved=%d", count, setup, broadcast, direct, count*(count-1), first.LAN.Copies, first.LAN.Saved)
	// Select an idle leaf deliberately. Its first unicast must cross the
	// existing mesh while direct ICE negotiation runs in the background.
	dst := sessions[count-2]
	if err := source.SendMessage(dst.id, "private"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		dst.mu.Lock()
		defer dst.mu.Unlock()
		p := dst.peers[source.id]
		return len(dst.messages) == 2 && dst.messages[1].Text == "private" && p.Plan.Primary != ""
	})
	for _, s := range sessions[:count-2] {
		s.mu.Lock()
		n := len(s.messages)
		s.mu.Unlock()
		if n != 1 {
			t.Fatalf("unicast leaked to %s", s.opts.Name)
		}
	}
	// Remove the first two volunteers in succession. Each survivor must
	// keep its IP and re-establish two direct links using mesh mail only.
	ips := make(map[*Session]string, count)
	for _, s := range sessions {
		s.mu.Lock()
		ips[s] = s.lan.view.IP
		s.mu.Unlock()
	}
	for round := 1; round <= 2; round++ {
		at := time.Now()
		sessions[round-1].Close()
		survivors := sessions[round:]
		waitFullRoom(t, survivors, photos)
		for _, s := range survivors {
			s.mu.Lock()
			stable := s.lan.view.IP == ips[s] && s.inviteCtx == nil
			s.mu.Unlock()
			if !stable {
				t.Fatal("address changed or unrequested invitation opened")
			}
		}
		t.Logf("volunteer %d left, %d survivors with two direct links and stable IPs in %v", round, len(survivors), time.Since(at))
	}
	if err := source.SendMessage("", "after failover"); err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions[2:] {
		waitFor(t, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.messages) > 0 && s.messages[len(s.messages)-1].Text == "after failover"
		})
	}
}

func waitFullRoom(t *testing.T, sessions []*Session, photos bool) {
	t.Helper()
	end := time.Now().Add(time.Minute)
	for {
		complete := true
		for _, s := range sessions {
			active, unknown, missing := 0, 0, 0
			s.mu.Lock()
			n, attached := len(s.peers), s.book != nil
			for _, p := range s.peers {
				if p.Plan.Primary != "" {
					active++
				} else if p.ViaID == "" {
					unknown++
				}
				if photos && !p.HasAvatar {
					missing++
				}
			}
			s.mu.Unlock()
			if n == len(sessions)-1 && attached && active >= 2 && unknown == 0 && missing == 0 {
				continue
			}
			if time.Now().After(end) {
				v := s.Status()
				t.Fatalf("node %s peers=%d live=%d no route=%d missing avatar=%d attached=%v warning=%s", v.Name, n, active, unknown, missing, attached, v.Warning)
			}
			complete = false
			break
		}
		if complete {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func BenchmarkRenew254(b *testing.B) {
	h := newBook("", "", nil)
	for i := range maxMembers {
		h.update(record{ID: fmt.Sprintf("%016x", i), Body: []byte("v")})
	}
	req := record{ID: "0000000000000000", Cursor: h.revision}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if len(h.update(req)) != 1 {
			b.Fatal("idle roster")
		}
	}
}
