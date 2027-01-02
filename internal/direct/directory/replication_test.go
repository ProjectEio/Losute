package directory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"

	"losute/internal/direct/wire"
)

func exampleChanges() meshDelta {
	const a, b = "0123456789abcdef", "fedcba9876543210"
	return meshDelta{
		Cards: []Record{
			{ID: a, Seq: 157, Beat: 64341, Order: 6723443, Slot: 3, Want: 2, Attached: true, AvatarSet: true, Avatar: []byte{8, 9, 10}, Body: []byte("ciphertext")},
			{ID: b, Seq: 528, Order: 74, Slot: 4, Want: 5, AvatarSet: true, Body: []byte{12, 13}},
		},
		Beats: map[string]uint64{a: 13857432, b: 18},
		Mail:  []meshMail{{From: a, To: b, Seq: 637, Body: []byte("candidates")}},
		Left:  []string{"cccccccccccccccc"},
		Need:  []string{"dddddddddddddddd"},
	}
}

func TestMeshWireFormat(t *testing.T) {
	d := exampleChanges()
	for _, v := range []meshDelta{d, {Have: d.Beats}} {
		raw := v.encode()
		for n := range raw {
			var bad meshDelta
			if bad.decode(raw[:n], v.Have != nil) {
				t.Fatal("accepted truncated transfer", n)
			}
		}
		var got meshDelta
		if !got.decode(raw, v.Have != nil) || !reflect.DeepEqual(got, v) {
			t.Fatalf("transfer mismatch %#v", got)
		}
		clear(raw)
		if !reflect.DeepEqual(v, got) {
			t.Fatal("retained page storage")
		}
	}
	d.Mail[0].Body = make([]byte, MaxLetter+1)
	var invalid meshDelta
	if invalid.decode(d.encode(), false) {
		t.Fatal("oversized letter accepted")
	}
}

func TestMeshPageSize(t *testing.T) {
	versions := make(map[string]uint64, maxMembers)
	for i := range maxMembers {
		versions[fmt.Sprintf("%016x", i)] = uint64(1 + i)
	}
	d := meshDelta{Beats: versions}
	jsonSize := func(v meshDelta) int {
		raw, err := json.Marshal(struct {
			Beats map[string]uint64 `json:",omitempty"`
			Cards []Record          `json:",omitempty"`
		}{v.Beats, v.Cards})
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	raw := d.encode()
	if len(raw)*2 >= jsonSize(d) {
		t.Fatal("excess lease refresh overhead")
	}
	t.Logf("254 heartbeats, binary=%d JSON=%d", len(raw), jsonSize(d))
	for i := range 10 {
		d.Cards = append(d.Cards, Record{ID: fmt.Sprintf("%016x", i), Seq: 1, Order: 10, Slot: byte(i + 1), Body: bytes.Repeat([]byte{11}, 320), AvatarSet: true, Avatar: bytes.Repeat([]byte{22}, 5460)})
	}
	raw = d.encode()
	if len(raw) >= 64<<10 {
		t.Fatal("oversized profile page")
	}
	t.Logf("254 heartbeats plus 10 profiles, binary=%d JSON=%d", len(raw), jsonSize(d))
}

func FuzzMeshPage(f *testing.F) {
	d := exampleChanges()
	f.Add(d.encode(), false)
	f.Add((&meshDelta{Have: d.Beats}).encode(), true)
	f.Add([]byte{}, false)
	f.Fuzz(func(t *testing.T, b []byte, inventory bool) {
		if len(b) > maxFragments*meshChunk {
			return
		}
		var delta meshDelta
		if !delta.decode(b, inventory) {
			return
		}
		var got meshDelta
		if !got.decode(delta.encode(), inventory) || !reflect.DeepEqual(delta, got) {
			t.Fatal("invalid canonical transfer")
		}
	})
}

func TestDuplicateInventory(t *testing.T) {
	const id = "1234567890abcdef"
	versions := wire.Encoder{2}
	for i := range 2 {
		versions.ID(id)
		versions.Number(uint64(i + 1))
	}
	var delta meshDelta
	if delta.decode(versions, true) {
		t.Fatal("duplicate inventory entry")
	}
}
