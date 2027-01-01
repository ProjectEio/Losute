package direct

import (
	"net/netip"
	"time"

	"losute/internal/traversal"
)

const (
	tcpObservationTTL = 2 * time.Minute
	tcpScanTargets    = 768
	tcpHalfTargets    = 384
	tcpSpraySockets   = 192
	tcpHalfSpray      = 128
	tcpSeqDiagA       = 85
	tcpSeqDiagB       = 140
)

func buildTCPSeqTargets(remote traversal.Offer, ascending bool) []netip.AddrPort {
	if ascending {
		ports := seqDiagonalTargets(remote.Port, int(remote.Delta), true, tcpSeqDiagA)
		out := make([]netip.AddrPort, 0, len(ports)*2)
		for range 2 {
			for _, pt := range ports {
				out = append(out, netip.AddrPortFrom(remote.Addr, pt))
			}
		}
		return out
	}
	ports := seqDiagonalTargets(remote.Port, int(remote.Delta), false, tcpSeqDiagB)
	out := make([]netip.AddrPort, len(ports))
	for i, pt := range ports {
		out[i] = netip.AddrPortFrom(remote.Addr, pt)
	}
	return out
}
