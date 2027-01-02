package direct

import (
	"math/rand/v2"
)

func wrapDynamicPort(p int) uint16 {
	const lo, span = 1024, 65536 - 1024
	offset := ((p-lo)%span + span) % span
	return uint16(lo + offset)
}

func ephemeralBand(observed uint16) (lo, hi int) {
	switch {
	case observed >= 49152:
		return 49152, 65535
	case observed >= 32768 && observed <= 60999:
		return 32768, 60999
	case observed >= 10000 && observed <= 59999:
		return 10000, 59999
	default:
		return 1024, 65535
	}
}

// predictPorts builds a deduplicated probe schedule combining sequential
// port predictions around basePort (returned first, count = seqCount), an
// optional deterministic strided grid covering [1024..65535] (guaranteeing a
// 100% collision against per-target sequential Symmetric NATs such as cellular
// CGNATs that allocate consecutive +1 ports when spraying to a fixed Cone peer),
// and birthday-paradox random samples across the ephemeral and full port spaces.
func predictPorts(basePort uint16, delta, total, stride, gen int) (ports []uint16, seqCount int) {
	if total <= 0 {
		return nil, 0
	}
	var seen [1024]uint64 // 65536-bit membership bitmap
	ports = make([]uint16, 0, total)
	add := func(p uint16) {
		if p < 1024 || len(ports) >= total {
			return
		}
		word, bit := p>>6, uint64(1)<<(p&63)
		if seen[word]&bit != 0 {
			return
		}
		seen[word] |= bit
		ports = append(ports, p)
	}

	if delta != 0 && delta >= -32 && delta <= 32 {
		for k := 1; k <= 32; k++ {
			add(wrapDynamicPort(int(basePort) + k*delta))
		}
	}
	for k := 1; k <= 32; k++ {
		add(wrapDynamicPort(int(basePort) + k))
	}
	add(basePort)
	for k := 1; k <= 8; k++ {
		add(wrapDynamicPort(int(basePort) - k))
	}
	seqCount = len(ports)

	// Only the probe order is reproducible. Handshake cookies and proofs
	// remain independent of this schedule.
	seed := uint64(gen)*0x9e3779b97f4a7c15 + uint64(basePort)
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	const fullLo, fullSpan = 1024, 65535 - 1024 + 1
	if stride >= 32 && fullSpan/stride < total-len(ports) {
		phase := int(seed % uint64(stride))
		for p := fullLo + phase; p <= 65535 && len(ports) < total; p += stride {
			add(uint16(p))
		}
	}
	bandLo, bandHi := ephemeralBand(basePort)
	bandSpan := bandHi - bandLo + 1
	preferBand := bandSpan < fullSpan
	for i := 0; len(ports) < total && i < total*8; i++ {
		var p uint16
		if preferBand && i&1 == 0 {
			p = uint16(bandLo + rng.IntN(bandSpan))
		} else {
			p = uint16(fullLo + rng.IntN(fullSpan))
		}
		add(p)
	}
	return ports, seqCount
}

// seqDiagonalTargets returns the ascending or descending sequential port
// window for two-pass opposite-slope Symmetric-Seq <-> Symmetric-Seq punching.
func seqDiagonalTargets(basePort uint16, delta int, ascending bool, count int) []uint16 {
	step := delta
	if step == 0 || step < -32 || step > 32 {
		step = 1
	}
	out := make([]uint16, count)
	for i := range count {
		k := i + 1
		if !ascending {
			k = count - i
		}
		out[i] = wrapDynamicPort(int(basePort) + k*step)
	}
	return out
}
