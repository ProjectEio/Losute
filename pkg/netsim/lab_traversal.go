package netsim

import (
	"math/rand"
	"net"
)

func checkBirthdayPunch(x, y *natRouter, a, b *net.UDPAddr) bool {
	if x.cfg.Type == NATPortRestrictedCone && (y.cfg.Type == NATSymmetricSeq || y.cfg.Type == NATSymmetricRandom) {
		return simulateBirthdayPair(x, a, y, b)
	}
	if y.cfg.Type == NATPortRestrictedCone && (x.cfg.Type == NATSymmetricSeq || x.cfg.Type == NATSymmetricRandom) {
		return simulateBirthdayPair(y, b, x, a)
	}
	if x.cfg.Type == NATSymmetricSeq && y.cfg.Type == NATSymmetricSeq {
		return simulateSeqDiagonal(x, a, y, b)
	}
	return false
}

// simulateBirthdayPair models the Cone scanner (1 socket, sequential prefix +
// random birthday probes) against the Symmetric sprayer (256 sockets).
func simulateBirthdayPair(cone *natRouter, conePub *net.UDPAddr, sym *natRouter, symPub *net.UDPAddr) bool {
	const spraySockets = 256
	const maxRounds = 6
	const roundProbes = 512

	// Simulate a fresh punch socket's STUN observation, matching birthdayPunch's
	// per-peer STUN probe on a new baseSock.
	if fresh := sym.allocSprayPorts(1); len(fresh) == 1 {
		symPub = &net.UDPAddr{IP: symPub.IP, Port: fresh[0]}
	}

	spray := sym.allocSprayPorts(spraySockets)
	if len(spray) == 0 {
		return false
	}
	open := make(map[int]bool, len(spray))
	for _, p := range spray {
		open[p] = true
	}

	probe := func(port int) bool {
		if port < 1024 || port > 65535 || !open[port] {
			return false
		}
		dst := &net.UDPAddr{IP: symPub.IP, Port: port}
		if _, ok := cone.translateOutbound(dst); !ok {
			return false
		}
		return cone.filterInboundIP(dst, conePub.IP, conePub.Port)
	}

	// Sequential prediction prefix around the STUN-observed port.
	delta := max(1, sym.cfg.PortDelta)
	for k := 1; k <= 32; k++ {
		if probe(symPub.Port+k*delta) || probe(symPub.Port+k) {
			return true
		}
	}
	if probe(symPub.Port) {
		return true
	}
	for k := 1; k <= 8; k++ {
		if probe(symPub.Port - k) {
			return true
		}
	}

	// Birthday-paradox random scan across the ephemeral space.
	rng := rand.New(rand.NewSource(int64(conePub.Port)<<16 ^ int64(symPub.Port)))
	for range maxRounds {
		for range roundProbes {
			if probe(10000 + rng.Intn(50000)) {
				return true
			}
		}
	}
	return false
}

// simulateSeqDiagonal models two-pass opposite-slope prediction between two
// sequential Symmetric NATs (95x2 ascending on x, 160 descending on y).
func simulateSeqDiagonal(x *natRouter, a *net.UDPAddr, y *natRouter, b *net.UDPAddr) bool {
	const wA, wB = 95, 160
	if freshA := x.allocSprayPorts(1); len(freshA) == 1 {
		a = &net.UDPAddr{IP: a.IP, Port: freshA[0]}
	}
	if freshB := y.allocSprayPorts(1); len(freshB) == 1 {
		b = &net.UDPAddr{IP: b.IP, Port: freshB[0]}
	}
	dA := max(1, x.cfg.PortDelta)
	dB := max(1, y.cfg.PortDelta)

	type pair struct{ src, dst int }
	xMap := make(map[pair]bool, 2*wA)
	for range 2 {
		ports := x.allocSprayPorts(wA)
		if len(ports) == 0 {
			return false
		}
		for k, srcPort := range ports {
			dstPort := b.Port + (k+1)*dB
			if dstPort > 65535 {
				continue
			}
			xMap[pair{src: srcPort, dst: dstPort}] = true
		}
	}
	yPorts := y.allocSprayPorts(wB)
	for j, srcPort := range yPorts {
		dstPort := a.Port + (wB-j)*dA
		if xMap[pair{src: dstPort, dst: srcPort}] {
			return true
		}
	}
	return false
}
