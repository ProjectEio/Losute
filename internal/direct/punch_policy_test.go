package direct

import (
	"slices"
	"testing"
)

func TestPredictPorts(t *testing.T) {
	ports, seqCount := predictPorts(50000, 2, punchScanTargets, punchSpraySockets/2, 42)
	if len(ports) != punchScanTargets {
		t.Fatalf("got %d ports, want %d", len(ports), punchScanTargets)
	}
	if seqCount < 32 || seqCount > 100 {
		t.Fatalf("unexpected seqCount %d", seqCount)
	}
	seen := make(map[uint16]bool, len(ports))
	for _, p := range ports {
		if p < 1024 {
			t.Fatalf("privileged port %d generated", p)
		}
		if seen[p] {
			t.Fatalf("duplicate port %d", p)
		}
		seen[p] = true
	}
	// First sequential predictions must include base+delta and base+2*delta.
	if ports[0] != 50002 || ports[1] != 50004 {
		t.Fatalf("unexpected sequential prefix: %v", ports[:4])
	}
	same, _ := predictPorts(50000, 2, punchScanTargets, punchSpraySockets/2, 42)
	next, _ := predictPorts(50000, 2, punchScanTargets, punchSpraySockets/2, 43)
	if !slices.Equal(ports, same) || slices.Equal(ports, next) || !slices.Equal(ports[:seqCount], next[:seqCount]) {
		t.Fatal("port schedule must be reproducible per generation and rotate only the sample set")
	}
}

func TestPredictPortsDeterministicGridCollision(t *testing.T) {
	// Against a (DstIP, DstPort)-hashed +1 Symmetric NAT (such as China Mobile
	// 5G CGNAT) that allocates M consecutive external ports [Q .. Q+M-1] when
	// spraying to a fixed Cone peer, the strided grid must guarantee a 100% hit
	// for EVERY possible starting port Q in [1024..65535].
	for _, tc := range []struct {
		name   string
		total  int
		stride int
	}{
		{"udp_2blade", punchScanTargets, punchSpraySockets / 2},
		{"tcp_1blade", tcpScanTargets, tcpSpraySockets},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ports, _ := predictPorts(20000, 0, tc.total, tc.stride, 12345)
			inSet := make([]bool, 65536)
			for _, p := range ports {
				inSet[p] = true
			}
			for q := 1024; q <= 65535; q++ {
				hit := false
				for off := range tc.stride {
					if inSet[wrapDynamicPort(q+off)] {
						hit = true
						break
					}
				}
				if !hit {
					t.Fatalf("stride=%d missed contiguous block starting at Q=%d", tc.stride, q)
				}
			}
		})
	}
}

func TestSeqDiagonalIntersectionExhaustive(t *testing.T) {
	for _, delta := range []int{1, 2} {
		for oA := 1; oA <= 30; oA++ {
			for oB := 1; oB <= 30; oB++ {
				pA, pB := uint16(30000), uint16(40000)
				targetsA := seqDiagonalTargets(pB, delta, true, punchSeqDiagA)
				targetsB := seqDiagonalTargets(pA, delta, false, punchSeqDiagB)

				type mapping struct{ src, dst uint16 }
				aMappings := make(map[mapping]bool, 2*punchSeqDiagA)
				nextA := int(pA) + oA*delta
				for range 2 {
					for _, dstB := range targetsA {
						aMappings[mapping{src: wrapDynamicPort(nextA), dst: dstB}] = true
						nextA += delta
					}
				}
				hit := false
				nextB := int(pB) + oB*delta
				for _, dstA := range targetsB {
					if aMappings[mapping{src: dstA, dst: wrapDynamicPort(nextB)}] {
						hit = true
						break
					}
					nextB += delta
				}
				if !hit {
					t.Fatalf("no intersection for delta=%d oA=%d oB=%d", delta, oA, oB)
				}
			}
		}
	}
}
