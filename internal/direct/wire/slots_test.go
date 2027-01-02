package wire

import (
	"slices"
	"testing"
)

func TestSlotMask(t *testing.T) {
	var a, b Slots
	for _, id := range []byte{254, 8, 7, 1, 8, 63, 128} {
		a.Add(id)
	}
	if got := slices.Collect(a.All); !slices.Equal(got, []byte{1, 7, 8, 63, 128, 254}) {
		t.Fatal("unexpected membership", got)
	}
	b.Add(255)
	if a.Intersects(b) || a.Has(0) {
		t.Fatal("reserved slot set")
	}
	b.Add(254)
	if !a.Intersects(b) || !b.Intersects(a) {
		t.Fatal("lost high slot")
	}
}
