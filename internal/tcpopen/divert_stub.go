//go:build !windows

package tcpopen

import "net/netip"

type punchShield struct{}

func openPunchShield(netip.Addr, uint16) *punchShield { return nil }

func (*punchShield) InjectSYN(netip.AddrPort, netip.AddrPort, uint8) bool { return false }

func (*punchShield) Close() {}
