package gf256

import (
	"bytes"
	"testing"
)

func TestReducePreservesPayload(t *testing.T) {
	// A zero column represents a missing source in the sliding window.
	a, b := []byte{0, 0, 1, 11, 7}, []byte{0, 1, 0, 31, 9}
	rows := [][]byte{bytes.Clone(a), bytes.Clone(b), make([]byte, len(a))}
	AddMul(rows[0], b, 53)
	AddMul(rows[2], a, 22)
	AddMul(rows[2], b, 2)
	if rank := Reduce(rows, 3); rank != 2 || !bytes.Equal(rows[0], b) || !bytes.Equal(rows[1], a) || !bytes.Equal(rows[2], make([]byte, len(a))) {
		t.Fatalf("unexpected rank or payload: %d %v", rank, rows)
	}
}
