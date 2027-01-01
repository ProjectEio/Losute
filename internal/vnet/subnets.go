package vnet

import (
	"errors"
	"net/netip"
)

// A room owns a /24 in 10.0.0.0/16. More specific LAN routes and
// broader private VPN routes both disqualify a candidate.
type Subnets [256]netip.Prefix

func (s *Subnets) exclude(p netip.Prefix) {
	const roomBits = 24
	if p.Bits() <= 0 || !p.Addr().Is4() {
		return
	}
	space := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 0}), 16)
	if !p.Overlaps(space) {
		return
	}
	first := int(p.Masked().Addr().As4()[2])
	count := 1 << (roomBits - min(roomBits, max(16, p.Bits())))
	for i := first; i < first+count; i++ {
		s[i] = p
	}
}

// Start at a random slot, visit every subnet once and leave system routes
// untouched if the entire room address space is occupied.
func (s *Subnets) Pick(start byte) (byte, error) {
	for i := range s {
		subnet := start + byte(i)
		if !s[subnet].IsValid() {
			return subnet, nil
		}
	}
	return 0, errors.New("10.0.0.0/16 内没有可用的虚拟网段，请检查本机路由")
}
