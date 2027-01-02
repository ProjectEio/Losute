package fec

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

func TestWindowFECSingleAndBurstRecovery(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))
	const total = 16
	seqs := make([]uint64, total)
	pkts := make([][]byte, total)
	for i := range total {
		seqs[i] = uint64(i + 1)
		// Variable lengths mixing tiny 64B mice and 1200B bulk packets!
		n := 64 + rng.IntN(1150)
		p := make([]byte, n)
		for j := range p {
			p[j] = byte(rng.IntN(256))
		}
		pkts[i] = p
	}

	// Simulate a 4-packet consecutive Gilbert-Elliott burst loss (seqs 5, 6, 7, 8)!
	lost := map[uint64]bool{5: true, 6: true, 7: true, 8: true}
	var dec WindowDecoder
	got := make(map[uint64][]byte)
	for i := range total {
		if !lost[seqs[i]] {
			dec.ObserveSource(seqs[i], pkts[i])
			got[seqs[i]] = pkts[i]
		}
	}

	// Emit 4 sliding-window Cauchy GF(2^8) repairs covering overlapping windows.
	repairs := []struct {
		id     byte
		lo, hi int
	}{
		{1, 0, 9},
		{2, 2, 11},
		{3, 4, 13},
		{4, 3, 15},
	}
	recTotal := 0
	for _, rp := range repairs {
		body := EncodeWindowRepair(rp.id, seqs[rp.lo:rp.hi+1], pkts[rp.lo:rp.hi+1])
		recTotal += dec.ObserveRepair(rp.id, seqs[rp.lo], seqs[rp.hi], body, func(seq uint64, payload []byte) {
			got[seq] = bytes.Clone(payload)
		})
	}
	if recTotal != 4 {
		t.Fatalf("recovered %d/4 consecutive burst-lost packets", recTotal)
	}
	for i := range total {
		if !bytes.Equal(got[seqs[i]], pkts[i]) {
			t.Fatalf("packet %d mismatch after burst recovery: got len=%d want len=%d", seqs[i], len(got[seqs[i]]), len(pkts[i]))
		}
	}
}
