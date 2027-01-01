package network

import (
	"net/netip"
	"sync"
	"time"

	"losute/internal/network/stunpool"
	"losute/pkg/stun"
)

var sharedSpace = netip.MustParsePrefix("100.64.0.0/10")

// PortMapping records observed port preservation for one transport.
// This only supplies an address for ICE. Reachability requires a
// successful peer exchange, even when several STUN servers agree.
type PortMapping struct {
	singleServer    bool
	mu              sync.Mutex
	local, external netip.Addr
	until           time.Time
}

func (m *PortMapping) Current(now time.Time) (netip.Addr, netip.Addr) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !now.Before(m.until) {
		return netip.Addr{}, netip.Addr{}
	}
	return m.local, m.external
}

// A missed round cannot prove a change. A conflicting response immediately
// invalidates the old address. Never reuse UDP evidence for a TCP listener.
func (m *PortMapping) Record(now time.Time, view stun.MappingView, local, external netip.AddrPort) bool {
	if view.Replies == 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.preservesPort(view, local, external) {
		m.local, m.external, m.until = netip.Addr{}, netip.Addr{}, time.Time{}
		return false
	}
	changed := m.local != local.Addr() || m.external != external.Addr() || !now.Before(m.until)
	m.local, m.external = local.Addr(), external.Addr()
	m.until = now.Add(2 * stunpool.IdleInterval)
	return changed
}

func (m *PortMapping) preservesPort(view stun.MappingView, local, external netip.AddrPort) bool {
	if view.Exits != 1 || local.Port() == 0 || local.Port() != external.Port() {
		return false
	}
	if view.Mode != "consistent" && !(m.singleServer && view.Mode == "single") {
		return false
	}
	a, b := local.Addr(), external.Addr()
	return a.Is4() && a.IsPrivate() && b.Is4() && b.IsGlobalUnicast() && !b.IsPrivate() && !sharedSpace.Contains(b)
}
