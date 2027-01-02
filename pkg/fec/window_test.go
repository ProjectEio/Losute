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

func TestWindowBoundaries(t *testing.T) {
	const last = ^uint64(0)
	var d WindowDecoder
	seqs := []uint64{last - 1, last}
	packets := [][]byte{{1, 2, 3}, {4, 5}}
	body := EncodeWindowRepair(1, seqs, packets)
	emit := func(seq uint64, data []byte) {
		if seq != last || !bytes.Equal(data, packets[1]) {
			t.Fatalf("bad reconstruction at ring boundary %d %x", seq, data)
		}
	}
	for range 2 {
		if d.ObserveRepair(1, last-1, last, body, emit) != 0 || d.count != 1 {
			t.Fatal("duplicate repair counted as independent")
		}
	}
	d.ObserveSource(last-1, packets[0])
	d.ObserveSource(last-1-winRingSize, packets[1])
	if d.Solve(emit) != 1 || d.Solve(emit) != 0 {
		t.Fatal("late source evicted a live entry or replayed a result")
	}
}

func TestEncodeWindowRepairIntoReuseAndDirtyDst(t *testing.T) {
	seqs := []uint64{10, 11, 12}
	pkts := [][]byte{{1, 2, 3, 4}, {5, 6}, {7, 8, 9}}
	want := EncodeWindowRepair(3, seqs, pkts)

	// Dirty caller buffer with sufficient capacity must be cleared and reused with 0 allocs.
	dst := make([]byte, 32)
	for i := range dst {
		dst[i] = 0xff
	}
	got := EncodeWindowRepairInto(dst, 3, seqs, pkts)
	if !bytes.Equal(got, want) || &got[0] != &dst[0] {
		t.Fatalf("expected reused buffer matching EncodeWindowRepair: got=%x want=%x", got, want)
	}
	if allocs := testing.AllocsPerRun(50, func() {
		_ = EncodeWindowRepairInto(dst, 3, seqs, pkts)
	}); allocs != 0 {
		t.Fatalf("expected 0 allocs when reusing dst, got %v", allocs)
	}

	// Undersized buffer allocates a fresh slice matching EncodeWindowRepair.
	short := make([]byte, 2)
	gotShort := EncodeWindowRepairInto(short, 3, seqs, pkts)
	if !bytes.Equal(gotShort, want) {
		t.Fatalf("undersized fallback mismatch: got=%x want=%x", gotShort, want)
	}
}
