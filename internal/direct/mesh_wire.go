package direct

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
)

// Both the invitation service and authenticated neighbors exchange compact binary
// frames containing raw ciphertext and eight-byte identities. Only immutable,
// origin-owned fields cross this boundary. Local revisions and forwarding hints stay local.
type meshWriter []byte

func (w *meshWriter) id(id string) {
	// Admission already checked the length and hex encoding.
	*w, _ = hex.AppendDecode(*w, []byte(id))
}
func (w *meshWriter) number(n uint64) { *w = binary.AppendUvarint(*w, n) }
func (w *meshWriter) blob(b []byte) {
	w.number(uint64(len(b)))
	*w = append(*w, b...)
}
func (w *meshWriter) versions(versions map[string]uint64) {
	w.number(uint64(len(versions)))
	for id, v := range versions {
		w.id(id)
		w.number(v)
	}
}

func (d *meshDelta) encode() []byte {
	// Most bytes are encrypted profiles or addressed descriptions.
	// Reserve their space up front to avoid copying a large buffer on growth.
	size := 16 + 10*(len(d.Beats)+len(d.Have)) + 8*(len(d.Left)+len(d.Need))
	for _, r := range d.Cards {
		size += 32 + len(r.Body) + len(r.Avatar)
	}
	for _, m := range d.Mail {
		size += 28 + len(m.Body)
	}
	w := make(meshWriter, 0, size)
	if len(d.Have) != 0 {
		w.versions(d.Have)
		return w
	}
	w.versions(d.Beats)
	w.number(uint64(len(d.Cards)))
	for _, r := range d.Cards {
		w.id(r.ID)
		var flags byte
		if r.Attached {
			flags |= 1
		}
		if r.AvatarSet {
			flags |= 2
		}
		w = append(w, r.Slot, r.Want, flags)
		w.number(r.Order)
		w.number(r.Seq)
		w.number(r.Beat)
		w.blob(r.Body)
		w.blob(r.Avatar)
	}
	w.number(uint64(len(d.Mail)))
	for _, m := range d.Mail {
		w.id(m.From)
		w.id(m.To)
		w.number(m.Seq)
		w.blob(m.Body)
	}
	w.number(uint64(len(d.Left)))
	for _, id := range d.Left {
		w.id(id)
	}
	w.number(uint64(len(d.Need)))
	for _, id := range d.Need {
		w.id(id)
	}
	return w
}

// A short field invalidates the entire transfer. Never allocate a slice
// based on an unchecked count or retain a page for one member's photo.
type meshReader struct {
	data    []byte
	invalid bool
}

func (r *meshReader) number() uint64 {
	n, size := binary.Uvarint(r.data)
	if size <= 0 {
		r.invalid = true
		return 0
	}
	r.data = r.data[size:]
	return n
}
func (r *meshReader) count(limit int) int {
	n := r.number()
	if n > uint64(limit) || n > uint64(len(r.data)) {
		r.invalid = true
		return 0
	}
	return int(n)
}
func (r *meshReader) id() string {
	if len(r.data) < 8 {
		r.invalid = true
		return ""
	}
	id := hex.EncodeToString(r.data[:8])
	r.data = r.data[8:]
	return id
}
func (r *meshReader) blob(limit int) []byte {
	size := r.count(limit)
	if size == 0 {
		return nil
	}
	b := bytes.Clone(r.data[:size])
	r.data = r.data[size:]
	return b
}
func (r *meshReader) versions() map[string]uint64 {
	n := r.count(maxMembers)
	if n == 0 {
		return nil
	}
	versions := make(map[string]uint64, n)
	for range n {
		id := r.id()
		if _, duplicate := versions[id]; duplicate || r.invalid {
			r.invalid = true
			return nil
		}
		versions[id] = r.number()
	}
	return versions
}

func (d *meshDelta) decode(data []byte, inventory bool) bool {
	r := meshReader{data: data}
	if inventory {
		d.Have = r.versions()
		return len(d.Have) > 0 && !r.invalid && len(r.data) == 0
	}
	d.Beats = r.versions()
	n := r.count(maxMembers)
	for range n {
		card := record{ID: r.id()}
		if r.invalid || len(r.data) < 3 || r.data[2] > 3 {
			return false
		}
		card.Slot, card.Want = r.data[0], r.data[1]
		card.Attached, card.AvatarSet = r.data[2]&1 != 0, r.data[2]&2 != 0
		r.data = r.data[3:]
		card.Order, card.Seq, card.Beat = r.number(), r.number(), r.number()
		card.Body, card.Avatar = r.blob(maxProfile), r.blob(maxAvatarEnvelope)
		d.Cards = append(d.Cards, card)
	}
	for range r.count(len(r.data) / 18) {
		mail := meshMail{From: r.id(), To: r.id(), Seq: r.number(), Body: r.blob(maxLetter)}
		if r.invalid {
			return false
		}
		d.Mail = append(d.Mail, mail)
	}
	for range r.count(len(r.data) / 8) {
		d.Left = append(d.Left, r.id())
	}
	for range r.count(maxMembers) {
		d.Need = append(d.Need, r.id())
	}
	return !r.invalid && len(r.data) == 0
}
