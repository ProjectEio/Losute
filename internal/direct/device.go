package direct

import (
	"runtime"
	"time"

	"losute/internal/loopback"
	"losute/internal/vnet"
	"losute/pkg/route"
)

const roomMTU = route.MaxPayload - 1 + vnet.SavedBytes

type roomDevice struct {
	vnet.Device
	ep      vnet.Endpoint
	mapper  *loopback.Device
	inject  chan injection
	changed notice
}

type injection struct {
	src, dst byte
	group    bool
	segment  vnet.Segment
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

	d := &roomDevice{Device: device, ep: ep, inject: make(chan injection, 64), changed: make(notice, 1)}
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
			continue
		}
		// Build validates the segment and reconstructs headers outside the room lock.
		b := d.ep.Build(buf, x.src, x.group, x.segment)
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
	p := s.lan.bySlot[slot]
	if !s.waitForAdmission(d, p, slot) || s.unicast(p, frame) != nil {
		s.lan.view.AdapterDrops++
	}
}

// Called with Session.mu held. Allow a saturated writer to drain without
// blocking the receive path. A new lease must never inherit a queued packet.
func (s *Session) waitForAdmission(d *roomDevice, p *peer, slot byte) bool {
	if p == nil {
		return true // unicast accounts for unknown destinations.
	}
	hop := s.peers[p.selected.Via]
	if hop == nil {
		hop = p
	}
	delay := hop.pacer.AdmissionDelay(hop.Plan, time.Now())
	if delay <= 0 {
		return true
	}
	ip := d.ep.IP
	s.mu.Unlock()
	select {
	case <-s.ctx.Done():
	case <-time.After(delay):
	}
	s.mu.Lock()
	return s.ctx.Err() == nil && s.lan.bySlot[slot] == p && ip == s.lan.prefix && d.ep.IP == ip
}

func (s *Session) injectPacket(p *peer, group bool, data []byte) {
	l := &s.lan
	d := l.device
	if d.ep.IP != l.prefix || l.bySlot[p.slot] != p {
		l.view.AdapterDrops++
		return
	}
	select {
	case d.inject <- injection{p.slot, d.ep.IP[3], group, data[1:]}:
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
