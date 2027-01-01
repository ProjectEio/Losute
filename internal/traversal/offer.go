// Package traversal derives connection hints from local observations and
// selects compatible peer roles. It has no sockets, timers, or room state.
package traversal

import (
	"net/netip"

	"losute/pkg/stun"
)

// Mode values are part of the existing encrypted offer. They describe
// observed mappings only. The peer still needs to prove reachability.
type Mode uint8

const (
	Unknown Mode = iota
	Stable
	Variable
	MultiExit
)

type Offer struct {
	Addr  netip.Addr
	Port  uint16
	Mode  Mode
	Delta int16
}

func (p Offer) Valid() bool {
	return p.Addr.Is4() && p.Addr.IsGlobalUnicast() && !p.Addr.IsPrivate() && p.Port >= 1024 && p.Mode <= MultiExit
}

// Use only this connection's endpoint. A single difference needs matching
// evidence on a separate socket on the same network. Never borrow a step
// (or a port) when this binding has insufficient or contrary evidence.
func FromObservation(latest netip.AddrPort, live, prior stun.MappingView) Offer {
	offer := Offer{Addr: latest.Addr(), Port: latest.Port(), Mode: toNATMode(live.Mode)}
	if live.Pattern == "sequential" || live.Pattern == "difference" && live.Delta == prior.Delta && (prior.Pattern == "difference" || prior.Pattern == "sequential") {
		offer.Delta = int16(live.Delta)
	}
	return offer
}

func toNATMode(mode string) Mode {
	switch mode {
	case "consistent":
		return Stable
	case "variable-port":
		return Variable
	case "rainbow":
		return MultiExit
	default:
		return Unknown
	}
}
