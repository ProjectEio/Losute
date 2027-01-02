package wire

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
)

// Encoder appends length-prefixed fields and fixed-width member IDs.
type Encoder []byte

func (w *Encoder) ID(id string) {
	// Admission already checked the length and hex encoding.
	*w, _ = hex.AppendDecode(*w, []byte(id))
}

func (w *Encoder) Number(n uint64) { *w = binary.AppendUvarint(*w, n) }

func (w *Encoder) Blob(b []byte) {
	w.Number(uint64(len(b)))
	*w = append(*w, b...)
}

// A short field invalidates the entire transfer. Never allocate a slice
// based on an unchecked count or retain a page for one member's photo.
type Decoder struct {
	data    []byte
	invalid bool
}

func NewDecoder(data []byte) Decoder { return Decoder{data: data} }

func (r *Decoder) Remaining() int { return len(r.data) }
func (r *Decoder) Failed() bool   { return r.invalid }
func (r *Decoder) Done() bool     { return !r.invalid && len(r.data) == 0 }
func (r *Decoder) Fail()          { r.invalid = true }

// Take borrows exactly n bytes from the frame until the caller releases it.
func (r *Decoder) Take(n int) []byte {
	if r.invalid || n < 0 || n > len(r.data) {
		r.Fail()
		return nil
	}
	field := r.data[:n:n]
	r.data = r.data[n:]
	return field
}

func (r *Decoder) Number() uint64 {
	if r.invalid {
		return 0
	}
	n, size := binary.Uvarint(r.data)
	if size <= 0 {
		r.Fail()
		return 0
	}
	r.data = r.data[size:]
	return n
}

func (r *Decoder) Count(limit int) int {
	n := r.Number()
	if limit < 0 || n > uint64(limit) || n > uint64(len(r.data)) {
		r.invalid = true
		return 0
	}
	return int(n)
}

func (r *Decoder) ID() string { return hex.EncodeToString(r.Take(8)) }

func (r *Decoder) Blob(limit int) []byte {
	size := r.Count(limit)
	if size == 0 {
		return nil
	}
	return bytes.Clone(r.Take(size))
}

func (w *Encoder) Text(s string) {
	w.Number(uint64(len(s)))
	*w = append(*w, s...)
}

func (r *Decoder) Byte() byte {
	b := r.Take(1)
	if b == nil {
		return 0
	}
	return b[0]
}

func (r *Decoder) Text(limit int) string { return string(r.Take(r.Count(limit))) }
