package direct

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"hash/crc32"
	"net"
	"net/netip"
	"strings"
	"time"

	"losute/internal/direct/directory"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const maxMembers = wire.MaxMembers

type LANView struct {
	Adapter                                                                   string
	AdapterError                                                              string
	AdapterDrops                                                              uint64
	Subnet, IP, MAC, Broadcast                                                string
	Polls, Unchanged, Letters                                                 uint64
	Unicast, Unknown, Broadcasts, Copies, Saved, Suppressed, Fanout, Received uint64
}

type switchboard struct {
	device                         *roomDevice
	view                           LANView
	prefix                         [4]byte
	bySlot                         [256]*peer
	recheck                        bool
	seq                            uint64
	outgoing, incoming, forwarding stormGuard
}

// The hardware address never leaves the host. A private per-process seed
// yields a locally administered unicast address for this invitation only.
func roomMAC(key string, identity [32]byte) string {
	mac := sha256.Sum256(append([]byte("losute/mac/"+key), identity[:]...))
	mac[0] = mac[0]&0xfc | 2
	return net.HardwareAddr(mac[:6]).String()
}

func (s *Session) start() error {
	s.lan.prefix = [4]byte{10, 0, s.invite.subnet, 0}
	s.lan.view = LANView{
		MAC:       roomMAC(s.invite.secret, s.opts.Identity),
		Subnet:    s.lan.addr(0) + "/24",
		Broadcast: s.lan.addr(255),
	}
	s.startDiscovery()
	if err := s.refresh(allowBootstrap); err != nil {
		return err
	}
	if s.opts.Access == "" {
		return nil
	}
	err := s.startDevice()
	if err != nil {
		s.leave()
	}
	return err
}

func validMAC(mac string) bool {
	h, err := net.ParseMAC(mac)
	return err == nil && len(h) == 6 && h[0]&3 == 2 && h.String() == mac
}

func (l *switchboard) preferred() byte {
	if l.prefix[3] != 0 {
		return l.prefix[3]
	}
	return byte(crc32.ChecksumIEEE([]byte(l.view.MAC))%maxMembers + 1)
}

func (l *switchboard) addr(slot byte) string {
	ip := l.prefix
	ip[3] = slot
	return netip.AddrFrom4(ip).String()
}

func (s *Session) indexRoom(self directory.Record) {
	l := &s.lan
	if l.prefix[3] != self.Slot {
		l.prefix[3] = self.Slot
		l.view.IP = l.addr(self.Slot)
	}
	if d := l.device; d != nil && d.ep.IP != l.prefix {
		d.changed.send()
	}
	old := l.bySlot
	l.bySlot = [256]*peer{}
	for _, p := range s.peers {
		if old[p.slot] != p {
			p.IP = l.addr(p.slot)
		}
		l.bySlot[p.slot] = p
	}
	var removed, added wire.Slots
	for slot, p := range &old {
		if p == l.bySlot[slot] {
			continue
		}
		if p != nil {
			if l.device != nil && l.device.mapper != nil {
				l.device.mapper.DropPeer(byte(slot))
			}
			removed.Add(byte(slot))
		} else {
			added.Add(byte(slot))
		}
	}
	if removed != (wire.Slots{}) {
		s.invalidateRoutes(removed)
		return
	}
	if added == (wire.Slots{}) {
		return
	}
	for _, p := range s.peers {
		if p.advert.missing.Intersects(added) {
			s.expandTable(p)
		}
	}
}

func (s *Session) unicast(p *peer, data []byte) error {
	if p == nil {
		s.lan.view.Unknown++
		return errors.New("目标不在网络地址表内")
	}
	s.activate(p)
	if err := s.send(p, data); err != nil {
		return err
	}
	s.lan.view.Unicast++
	return nil
}

// SendMessage targets a member's stable ID. An empty ID broadcasts to the room.
func (s *Session) SendMessage(id, text string) error {
	if strings.TrimSpace(text) == "" || len(text) >= route.MaxPayload {
		return fmt.Errorf("消息需 1–%d 字节", route.MaxPayload-1)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	data := append([]byte{appText}, text...)
	var dest string
	if id == "" {
		if err := s.broadcast(data); err != nil {
			return err
		}
	} else {
		p := s.peers[id]
		if err := s.unicast(p, data); err != nil {
			return err
		}
		dest = p.IP
	}
	s.addMessage(Message{From: s.opts.Name, FromIP: s.lan.view.IP, Text: text, Target: dest, Mine: true})
	return nil
}

// Assign IDs locally. Multiple messages can share a timestamp, and the
// first entry changes when the dashboard's rolling history is full.
func (s *Session) addMessage(m Message) {
	m.ID = 1
	if n := len(s.messages); n != 0 {
		m.ID = s.messages[n-1].ID + 1
	}
	m.Time = time.Now().UnixMilli()
	s.messages = append(s.messages, m)
	if len(s.messages) > 40 {
		s.messages = s.messages[1:]
	}
}
