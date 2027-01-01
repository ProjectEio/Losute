package direct

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"losute/internal/vnet"
	"losute/pkg/route"
)

func pacingRoom(ctx context.Context, members int) (*Session, []*peer) {
	s, links := benchmarkRoom(members, true, time.Now())
	s.ctx = ctx
	s.lan.device = &roomDevice{ep: vnet.Endpoint{IP: s.lan.prefix}}
	for _, p := range links {
		p.paths["udp4"].out = make(chan route.Packet, 128)
	}
	return s, links
}

func (s *Session) offerPacket(p *peer, value byte) {
	dst := vnet.Endpoint{IP: s.lan.prefix}
	dst.IP[3] = p.slot
	data := make([]byte, 960)
	data[0] = value
	packet := dst.Build(make([]byte, roomMTU), s.lan.prefix[3], false, udpSegment(data))
	s.sendDevicePacket(s.lan.device, packet)
	clear(packet)
}

func TestDeviceFairness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, links := pacingRoom(t.Context(), 3)
		slow, fast := links[0], links[1]
		begin := time.Now()
		s.offerPacket(slow, 1)
		s.offerPacket(slow, 2)
		s.offerPacket(slow, 3)
		s.offerPacket(fast, 4)
		elapsed := time.Since(begin)
		t.Logf("unrelated member waited %v behind two paced frames", elapsed)
		if elapsed != 0 || len(fast.paths["udp4"].out) != 1 {
			t.Error("blocked a different destination")
		}
		s.workers.Wait()
		out := slow.paths["udp4"].out
		if len(out) != 3 || s.lan.view.AdapterDrops != 0 {
			t.Fatal(len(out), s.lan.view)
		}
		var decoder route.Decoder
		for i := 1; i <= 3; i++ {
			packet := <-out
			data, _ := decoder.Push(packet.Frame)
			if len(data) != 970 || data[10] != byte(i) || packet.At.Before(begin.Add(time.Duration(i-1)*16*time.Millisecond)) {
				t.Fatal("wrong order, payload or serialization time", i, len(data), packet.At.Sub(begin))
			}
		}
	})
}
