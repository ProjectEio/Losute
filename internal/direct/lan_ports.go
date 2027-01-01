package direct

import (
	"errors"
	"net/netip"

	"losute/internal/loopback"
)

func (s *Session) localNetworks() []netip.Prefix {
	return s.plan.Load().Snapshot.LAN
}

// Resolve the authenticated member while holding the same lock used to
// reindex the network. The client cannot supply a host IP or arbitrary route.
func (s *Session) OpenPort(rule loopback.Share) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.lan.device
	if s.opts.Access != Mapping || d == nil || d.mapper == nil || d.ep.IP != s.lan.prefix {
		return errors.New("请在反向代理模式下开启端口映射")
	}
	p := s.peers[rule.PeerID]
	if p == nil || p.slot == 0 || s.lan.bySlot[p.slot] != p {
		return errors.New("成员已离开网络")
	}
	addr := s.lan.prefix
	addr[3] = p.slot
	return d.mapper.Listen(rule, netip.AddrFrom4(addr), s.localNetworks)
}

func (s *Session) ClosePort(peerID string, listenPort uint16) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	d := s.lan.device
	if d == nil || d.mapper == nil {
		return errors.New("反向代理已关闭")
	}
	return d.mapper.Unlisten(peerID, listenPort)
}
