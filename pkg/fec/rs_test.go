package fec

import (
	"bytes"
	"errors"
	"math"
	"math/rand"
	"testing"
)

func TestRestoreReusedBuffers(t *testing.T) {
	rng := rand.New(rand.NewSource(703))
	for _, k := range []int{1, 2, 3, 6, 16, 252} {
		c, err := NewRSCoder(k, 3)
		if err != nil {
			t.Fatal(err)
		}
		data := make([][]byte, k)
		for i := range data {
			data[i] = make([]byte, 137)
			rng.Read(data[i])
		}
		parity := make([][]byte, 3)
		for i := range parity {
			parity[i] = bytes.Repeat([]byte{0x55}, 137)
		}
		if err := c.EncodeParityInto(data, parity); err != nil {
			t.Fatal(err)
		}
		for j, repair := range parity {
			// Only one parity shard is available. Known input and output
			// regions coincide, while the erased slot retains old bytes.
			lost := rng.Intn(k)
			out := make([][]byte, k)
			for i := range out {
				out[i] = bytes.Clone(data[i])
			}
			shards := make([][]byte, k+3)
			copy(shards, out)
			shards[lost], shards[k+j] = nil, repair
			rng.Read(out[lost])
			if err := c.ReconstructInto(shards, out); err != nil {
				t.Fatal(err)
			}
			for i := range data {
				if !bytes.Equal(out[i], data[i]) {
					t.Fatalf("k=%d lost=%d parity=%d index=%d", k, lost, j, i)
				}
			}
		}
	}
}

func TestShardBufferErrors(t *testing.T) {
	for _, v := range [][2]int{{math.MaxInt, 1}, {1, math.MaxInt}, {-1, 2}, {2, -1}, {0, 0}} {
		if _, err := NewRSCoder(v[0], v[1]); !errors.Is(err, ErrInvalidParams) {
			t.Fatal(v, err)
		}
	}
	c, _ := NewRSCoder(2, 1)
	dst := [][]byte{{1, 2}, {3, 4}}
	if !errors.Is(c.EncodeParityInto(dst, nil), ErrInvalidParams) || !errors.Is(c.EncodeParityInto(dst, [][]byte{{0}}), ErrShardSize) {
		t.Fatal("invalid parity destination")
	}
	for _, v := range []struct {
		in, out [][]byte
		want    error
	}{
		{dst, dst, ErrInvalidParams},
		{[][]byte{nil, nil, {1, 2}}, dst, ErrTooFewShards},
		{[][]byte{{0}, {1, 2}, nil}, dst, ErrShardSize},
		{[][]byte{{1, 2}, nil, {3, 4}}, [][]byte{{1, 2}, {0}}, ErrShardSize},
	} {
		if err := c.ReconstructInto(v.in, v.out); !errors.Is(err, v.want) {
			t.Errorf("got %v want %v", err, v.want)
		}
	}
}

func TestRSCoderAllErasurePatterns(t *testing.T) {
	coder, err := NewRSCoder(4, 3)
	if err != nil {
		t.Fatalf("NewRSCoder failed: %v", err)
	}
	rng := rand.New(rand.NewSource(42))
	data := make([][]byte, 4)
	for i := range data {
		buf := make([]byte, 128)
		rng.Read(buf)
		data[i] = buf
	}
	parity := make([][]byte, coder.ParityShards)
	for i := range parity {
		parity[i] = make([]byte, len(data[0]))
	}
	if err := coder.EncodeParityInto(data, parity); err != nil {
		t.Fatal(err)
	}
	rec := make([][]byte, len(data))
	for i := range rec {
		rec[i] = make([]byte, len(data[i]))
	}

	// Test dropping any 3 out of 7 shards (including all-burst drops).
	for drop1 := 0; drop1 < 7; drop1++ {
		for drop2 := drop1 + 1; drop2 < 7; drop2++ {
			for drop3 := drop2 + 1; drop3 < 7; drop3++ {
				var shards [7][]byte
				copy(shards[:4], data)
				copy(shards[4:], parity)
				shards[drop1] = nil
				shards[drop2] = nil
				shards[drop3] = nil

				if err := coder.ReconstructInto(shards[:], rec); err != nil {
					t.Fatalf("reconstruct failed for drops (%d,%d,%d): %v", drop1, drop2, drop3, err)
				}
				for i := 0; i < 4; i++ {
					if !bytes.Equal(rec[i], data[i]) {
						t.Fatalf("shard %d mismatch for drops (%d,%d,%d)", i, drop1, drop2, drop3)
					}
				}
			}
		}
	}
}

func TestAdaptiveCongestionBrake(t *testing.T) {

	// Clean link -> M=0
	d := Decide(LinkStats{LossRate: 0.0, CurrentRTTMs: 20, MinRTTMs: 20, AvailablePaths: 2})
	if d.ParityShards != 0 || d.CongestionBraked {
		t.Fatalf("expected M=0 on clean link, got %+v", d)
	}

	// Random/Burst loss without RTT spike -> scale up M and multipath dup
	d = Decide(LinkStats{LossRate: 0.15, MaxBurstLoss: 3, CurrentRTTMs: 25, MinRTTMs: 22, AvailablePaths: 2})
	if d.ParityShards < 3 || d.CongestionBraked || !d.DuplicateAcrossMP {
		t.Fatalf("expected aggressive FEC + MP dup on non-congestive burst loss, got %+v", d)
	}

	// Congestion loss (RTT inflated from 25ms to 120ms) -> brake FEC!
	d = Decide(LinkStats{LossRate: 0.18, MaxBurstLoss: 3, CurrentRTTMs: 120, MinRTTMs: 25, AvailablePaths: 2})
	if !d.CongestionBraked || d.ParityShards > 1 {
		t.Fatalf("expected congestion brake with capped M<=1, got %+v", d)
	}
}
