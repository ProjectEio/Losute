package vnet

import (
	"fmt"
	"math/rand/v2"
	"testing"
)

// Sum the bytes individually to check every alignment and odd final byte.
func TestChecksumLengths(t *testing.T) {
	rng := rand.New(rand.NewPCG(7919, 23))
	var buf [1508]byte
	for i := range buf {
		buf[i] = byte(rng.Uint32())
	}
	for offset := range 8 {
		for n := 0; n <= 1500; n++ {
			b := buf[offset : offset+n]
			initial := uint32(17 + n)
			sum := initial
			for i, v := range b {
				if i&1 == 0 {
					sum += uint32(v) << 8
				} else {
					sum += uint32(v)
				}
			}
			for sum > 65535 {
				sum = (sum & 65535) + (sum >> 16)
			}
			if got := checksum(b, initial); got != ^uint16(sum) {
				t.Fatalf("offset=%d length=%d got %x, want %x", offset, n, got, ^uint16(sum))
			}
		}
	}
}

func BenchmarkChecksum(b *testing.B) {
	for _, n := range []int{20, 97, 960, 1488} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			buf := make([]byte, n)
			b.SetBytes(int64(n))
			for b.Loop() {
				checksum(buf, 17)
			}
		})
	}
}
