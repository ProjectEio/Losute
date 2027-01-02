package wire

import (
	"bytes"
	"testing"
)

func TestFieldBoundaries(t *testing.T) {
	const id = "0123456789abcdef"
	var w Encoder
	w.ID(id)
	w.Text("abc")
	w.Number(300)
	w.Blob([]byte{1, 2})
	for end := 0; end <= len(w); end++ {
		r := NewDecoder(w[:end])
		key, text, n, b := r.ID(), r.Text(3), r.Number(), r.Blob(2)
		if end < len(w) {
			if r.Done() || !r.Failed() || r.Take(0) != nil {
				t.Fatalf("accepted prefix of %d bytes", end)
			}
			continue
		}
		clear(w)
		if !r.Done() || key != id || text != "abc" || n != 300 || !bytes.Equal(b, []byte{1, 2}) {
			t.Fatal("decoded record retained the receive buffer")
		}
	}
}

func TestInvalidCount(t *testing.T) {
	for _, data := range [][]byte{{3, 1, 2, 3}, {2, 1}, {128}, bytes.Repeat([]byte{255}, 11)} {
		r := NewDecoder(data)
		if r.Blob(2) != nil || !r.Failed() {
			t.Fatalf("accepted invalid length %x", data)
		}
	}
}
