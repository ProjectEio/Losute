package direct

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"losute/internal/vnet"
	"losute/pkg/route"
)

func TestAdmissionTimerReuse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var w admissionTimer
		signal := make(notice, 1)
		signal.send()
		start := time.Now()
		w.wait(interval, signal, t.Context().Done())
		timer := w.timer
		w.wait(2*interval, signal, t.Context().Done())
		if w.timer != timer || time.Since(start) != 2*interval {
			t.Fatal("stale timer wake or second allocation")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		w.wait(interval, nil, ctx.Done())
		if time.Since(start) != 2*interval {
			t.Fatal("blocked on cancelled timer")
		}
	})
}

func pacingRoom(ctx context.Context, members int) (*Session, []*peer) {
	s, links := benchmarkRoom(members, true, time.Now())
	s.ctx = ctx
	s.lan.device = &roomDevice{ep: vnet.Endpoint{IP: s.lan.prefix}}
	for _, p := range links {
		p.paths["udp4"].out = make(chan route.Packet, writerSlots)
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

func TestPacedBurstUsesFeedbackWindow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, links := pacingRoom(t.Context(), 3)
		slow := links[0]
		// Five packets serialize over more than one writer reservation
		// window, but the source burst fits in one feedback interval.
		for i := range 5 {
			s.offerPacket(slow, byte(i))
		}
		s.workers.Wait()
		if slow.Sent != 5 || s.lan.view.AdapterDrops != 0 {
			t.Fatal("discarded a paced burst", slow.Sent, s.lan.view.AdapterDrops)
		}
	})
}

func TestDeviceQueueBoundAndLease(t *testing.T) {
	for _, reason := range []string{"timeout", "removed", "renumbered", "cancelled"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s, links := pacingRoom(ctx, 3)
				p := links[0]
				p.writable = make(notice, 1)
				out := p.paths["udp4"].out
				for range cap(out) {
					out <- route.Packet{}
				}
				wanted := len(deviceQueue{}.ring) + 3
				for i := range wanted {
					s.offerPacket(p, byte(i))
				}
				synctest.Wait()
				s.mu.Lock()
				if p.pending == nil || p.pending.size != len(p.pending.ring) || s.lan.view.AdapterDrops != 3 {
					s.mu.Unlock()
					t.Fatal("unbounded queue or unexpected drop count")
				}
				switch reason {
				case "removed":
					s.lan.bySlot[p.slot] = links[1]
				case "renumbered":
					s.lan.prefix[3]--
				case "cancelled":
					cancel()
				}
				if reason != "timeout" {
					for len(out) > 0 {
						<-out
					}
					p.writable.send()
				}
				s.mu.Unlock()
				s.workers.Wait()
				if p.pending != nil || s.lan.view.AdapterDrops != uint64(wanted) || p.Sent > 0 {
					t.Fatal("deferred data escaped its original queue", p.Sent, s.lan.view.AdapterDrops)
				}
			})
		})
	}
}

func TestDeviceWriterBackpressure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, links := pacingRoom(t.Context(), 2)
		p := links[0]
		p.writable = make(notice, 1)
		out := p.paths["udp4"].out
		for range cap(out) {
			out <- route.Packet{}
		}
		begin := time.Now()
		go func() {
			time.Sleep(2 * time.Millisecond)
			for len(out) > writerResume {
				<-out
			}
			p.writable.send()
		}()
		s.offerPacket(p, 1)
		if time.Since(begin) != 2*time.Millisecond || p.Sent != 1 || p.Dropped != 0 || s.lan.view.AdapterDrops != 0 {
			t.Fatal("one-to-one device failed to resume on space", time.Since(begin), p.Sent, p.Dropped)
		}
	})
}

func TestStreamAdmissionUsesBoundWriter(t *testing.T) {
	s, links := pacingRoom(t.Context(), 3)
	p := links[0]
	p.writable = make(notice, 1)
	p.Plan.Paths = append(p.Plan.Paths, route.Sample{Name: "tcp6", Up: true, RTT: 30})
	p.Plan.Secondary = "tcp6"
	p.paths["tcp6"] = &path{out: make(chan route.Packet, writerSlots)}
	tcp := make([]byte, 2+20)
	tcp[0], tcp[1], tcp[3], tcp[5], tcp[14] = appSegment, 6, 1, 2, 5<<4
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.sendDirect(p, tcp, false); err != nil {
		t.Fatal(err)
	}
	out := p.paths["udp4"].out
	for len(out) < writerPause {
		out <- route.Packet{}
	}
	if delay, ready := s.admission(p, tcp, time.Now()); delay <= 0 || ready != p.writable {
		t.Fatal("idle sibling concealed writer backpressure")
	}
	udp := append([]byte{appSegment}, udpSegment([]byte("udp"))...)
	if delay, _ := s.admission(p, udp, time.Now()); delay != 0 {
		t.Fatal("unrelated UDP blocked", delay)
	}
}

func TestDeferredDeviceRejectsOversize(t *testing.T) {
	s, links := pacingRoom(t.Context(), 3)
	p := links[0]
	s.deferDevice(s.lan.device, p, p.slot, make([]byte, roomMTU+1), time.Now())
	if s.lan.view.AdapterDrops != 1 || p.pending != nil {
		t.Fatal("oversized frame entered the deferred queue")
	}
}

func TestSlowWriterWakesBeforeAdmissionExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, links := pacingRoom(t.Context(), 2)
		p := links[0]
		p.writable = make(notice, 1)
		begin := time.Now()
		l := livePath{peer: p, path: p.paths["udp4"]}
		out := l.path.out
		for range streamPause {
			out <- route.Packet{}
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for range writerBatch {
				time.Sleep(2 * time.Millisecond)
				<-out
				l.notifyWritable(len(out))
			}
		}()
		tcp := make([]byte, 2+20)
		tcp[0], tcp[1], tcp[3], tcp[5], tcp[14] = appSegment, 6, 1, 2, 5<<4
		s.mu.Lock()
		ok := s.waitForAdmission(s.lan.device, p, p.slot, s.lan.prefix, tcp, begin.Add(route.MaxQueue), &admissionTimer{})
		s.mu.Unlock()
		elapsed := time.Since(begin)
		<-done
		if !ok || elapsed != (streamPause-streamResume)*2*time.Millisecond {
			t.Fatalf("wait=%v admitted=%t", elapsed, ok)
		}
	})
}
