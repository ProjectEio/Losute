package wire

import "math/bits"

// Slots is a fixed-size member selection indexed by the assigned address byte.
type Slots [32]byte

func (t *Slots) Add(slot byte)      { t[slot/8] |= 1 << (slot % 8) }
func (t *Slots) Has(slot byte) bool { return t[slot/8]&(1<<(slot%8)) != 0 }

func (t *Slots) All(yield func(byte) bool) {
	for i, word := range t {
		for word != 0 {
			if !yield(byte(8*i + bits.TrailingZeros8(word))) {
				return
			}
			word &= word - 1
		}
	}
}

func (t *Slots) Intersects(other Slots) bool {
	for i, word := range t {
		if word&other[i] != 0 {
			return true
		}
	}
	return false
}
