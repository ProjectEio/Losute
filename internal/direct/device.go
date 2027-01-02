package direct

import (
	"runtime"

	"losute/internal/loopback"
	"losute/internal/vnet"
	"losute/pkg/route"
)

// Fit full virtual TCP/UDP datagrams inside one standard 1500-byte IPv6/IPv4
// UDP tunnel packet (IPv6 Limit = 1394B; 1400 - 18 = 1382B payload, fitting
// WindowFEC 1384B <= 1394B and even PPPoE 1492B IPv6 <= 1386B) so bulk streams
// avoid K=2 sharding.
const roomMTU = 1400

type roomDevice struct {
	vnet.Device
	ep      vnet.Endpoint
	mapper  *loopback.Device
	inject  chan injection
	changed notice
	wait    admissionTimer // owned by readDevice
}

type injection struct {
	src, dst byte
	group    bool
	packet   route.Datagram
	raw      *rxFrame
}

func (s *Session) startDevice() error {
	ep := vnet.Endpoint{IP: s.lan.prefix}
	name := "Wintun"
	open := s.opts.OpenDevice
	if s.opts.Access == Mapping {
		name, open = "127.0.0.1", loopback.Open
	} else if runtime.GOOS == "android" {
		name = "Android VPN"
	}
	if open == nil {
		open = vnet.Open
	}
	device, err := open(s.ctx, ep, roomMTU)
	if err != nil {
		return err
	}

	// Absorb one writer's burst even when the device goroutine wakes late.
	d := &roomDevice{Device: device, ep: ep, inject: make(chan injection, historySlots), changed: make(notice, 1)}
	d.mapper, _ = device.(*loopback.Device)
	s.mu.Lock()
	s.lan.device = d
	s.lan.view.Adapter = name
	s.mu.Unlock()
	s.workers.Go(func() { s.runDevice(d) })
	return nil
}

// One owner shuts down both directions before releasing the ring. No Windows
// calls or packet checksums hold the room's forwarding lock.
func (s *Session) runDevice(d *roomDevice) {
	defer d.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.writeDevice(d)
	}()
	err := s.readDevice(d)
	s.mu.Lock()
	s.lan.device = nil
	s.lan.view.Adapter = ""
	if err != nil && s.ctx.Err() == nil {
		s.lan.view.AdapterError = "虚拟网卡已停止 · " + err.Error()
	}
	s.mu.Unlock()
	close(d.inject)
	<-done
	// Cancellation may have stopped the writer before it drained the queue.
	for x := range d.inject {
		x.packet.Release()
		releaseRxFrame(x.raw)
	}
}

func (s *Session) writeDevice(d *roomDevice) {
	buf := make([]byte, roomMTU)
	for {
		var x injection
		select {
		case <-s.ctx.Done():
			return
		case <-d.changed:
			s.reassign(d)
			continue
		case packet, ok := <-d.inject:
			if !ok {
				return
			}
			x = packet
		}
		if x.dst != d.ep.IP[3] {
			x.packet.Release()
			releaseRxFrame(x.raw)
			continue
		}
		// Build validates the segment and reconstructs headers outside the room lock.
		b := d.ep.Build(buf, x.src, x.group, x.packet.Data)
		x.packet.Release()
		releaseRxFrame(x.raw)
		if len(b) == 0 || d.Write(b) != nil {
			s.mu.Lock()
			s.lan.view.AdapterDrops++
			s.mu.Unlock()
		}
	}
}

func (s *Session) reassign(d *roomDevice) {
	s.mu.Lock()
	ip := s.lan.prefix
	s.mu.Unlock()
	if ip == d.ep.IP {
		return
	}
	err := d.SetIP(ip)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lan.view.AdapterError = "更新虚拟 IP 失败 · " + err.Error()
		return
	}
	d.ep.IP = ip
	s.lan.view.AdapterError = ""
}

func (s *Session) readDevice(d *roomDevice) error {
	buf := make([]byte, roomMTU)
	for s.ctx.Err() == nil {
		n, err := d.Read(buf)
		if err != nil {
			return err
		}
		if n > 0 {
			s.sendDevicePacket(d, buf[:n])
		}
	}
	return s.ctx.Err()
}

func (s *Session) sendDevicePacket(d *roomDevice, packet []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot, segment := d.ep.Parse(packet)
	if segment == nil || d.ep.IP != s.lan.prefix {
		return
	}
	// Parse reused the end of the IP header. Prepend the application
	// type in the next spare byte. Schedule copies before the next read.
	frame := packet[vnet.SavedBytes-1:]
	frame[0] = appSegment
	if slot == 255 {
		if s.broadcast(frame) != nil {
			s.lan.view.AdapterDrops++
		}
		return
	}
	s.dispatchDevice(d, slot, frame)
}

func (s *Session) injectPacket(p *peer, group bool, packet *route.Datagram, owned **rxFrame) {
	l := &s.lan
	d := l.device
	if d.ep.IP != l.prefix || l.bySlot[p.slot] != p {
		l.view.AdapterDrops++
		return
	}
	var raw *rxFrame
	if owned != nil {
		raw = *owned
	}
	select {
	case d.inject <- injection{p.slot, d.ep.IP[3], group, *packet, raw}:
		*packet = route.Datagram{} // writeDevice owns the storage now.
		if owned != nil {
			*owned = nil
		}
	default:
		l.view.AdapterDrops++
	}
}

// MappedAddress permits the dashboard's own virtual host name, while
// its session credential remains mandatory for API requests.
func (s *Session) MappedAddress(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts.Access == Mapping && s.lan.device != nil && s.ctx.Err() == nil && s.lan.view.IP == host && host != ""
}
