package fec

import (
	"bytes"
	"testing"
)

// Shards start after the wire header and often end in a partial vector.
// Compare every coefficient against scalar multiplication, including
// unaligned slices. Verify the neighboring bytes and the read-only input.
func TestShardArithmetic(t *testing.T) {
	const size = 1153 + 32
	var input, base [size]byte
	for i := range size {
		input[i], base[i] = byte(13*i+31), byte(91*i+43)
	}
	src := input
	for c := range 256 {
		for _, length := range []int{0, 1, 7, 8, 15, 16, 17, 31, 32, 33, 255, 256, 320, 1153} {
			for offset := range 16 {
				i, j := 1+offset, 16-offset
				got, want := base, base
				for k := range length {
					want[i+k] ^= gfMul(byte(c), input[j+k])
				}
				gfAddMulSlice(got[i:i+length], src[j:j+length], byte(c))
				if !bytes.Equal(got[:], want[:]) || src != input {
					t.Fatalf("bad shard c=%d size=%d offset=%d", c, length, offset)
				}
			}
		}
	}
}
