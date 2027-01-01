package fec

import (
	"testing"
)

func BenchmarkEncodeParity(b *testing.B) {
	c, err := NewRSCoder(4, 2)
	if err != nil {
		b.Fatal(err)
	}
	const shardSize = 1153
	data := make([][]byte, c.DataShards)
	for i := range data {
		buf := make([]byte, shardSize)
		for j := range buf {
			buf[j] = byte(i*37 + j*13 + 1)
		}
		data[i] = buf
	}
	parity := make([][]byte, c.ParityShards)
	for i := range parity {
		parity[i] = make([]byte, shardSize)
	}
	b.SetBytes(int64(shardSize * c.DataShards))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := c.EncodeParityInto(data, parity); err != nil {
			b.Fatal(err)
		}
	}
}
