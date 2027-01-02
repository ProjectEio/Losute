package directory

import "losute/internal/direct/wire"

func writeVersions(w *wire.Encoder, versions map[string]uint64) {
	w.Number(uint64(len(versions)))
	for id, v := range versions {
		w.ID(id)
		w.Number(v)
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
	w := make(wire.Encoder, 0, size)
	if len(d.Have) != 0 {
		writeVersions(&w, d.Have)
		return w
	}
	writeVersions(&w, d.Beats)
	w.Number(uint64(len(d.Cards)))
	for _, r := range d.Cards {
		w.ID(r.ID)
		var flags byte
		if r.Attached {
			flags |= 1
		}
		if r.AvatarSet {
			flags |= 2
		}
		w = append(w, r.Slot, r.Want, flags)
		w.Number(r.Order)
		w.Number(r.Seq)
		w.Number(r.Beat)
		w.Blob(r.Body)
		w.Blob(r.Avatar)
	}
	w.Number(uint64(len(d.Mail)))
	for _, m := range d.Mail {
		w.ID(m.From)
		w.ID(m.To)
		w.Number(m.Seq)
		w.Blob(m.Body)
	}
	w.Number(uint64(len(d.Left)))
	for _, id := range d.Left {
		w.ID(id)
	}
	w.Number(uint64(len(d.Need)))
	for _, id := range d.Need {
		w.ID(id)
	}
	return w
}

func readVersions(r *wire.Decoder) map[string]uint64 {
	n := r.Count(maxMembers)
	if n == 0 {
		return nil
	}
	versions := make(map[string]uint64, n)
	for range n {
		id := r.ID()
		if _, duplicate := versions[id]; duplicate || r.Failed() {
			r.Fail()
			return nil
		}
		versions[id] = r.Number()
	}
	return versions
}

func (d *meshDelta) decode(data []byte, inventory bool) bool {
	r := wire.NewDecoder(data)
	if inventory {
		d.Have = readVersions(&r)
		return len(d.Have) > 0 && r.Done()
	}
	d.Beats = readVersions(&r)
	n := r.Count(maxMembers)
	for range n {
		card := Record{ID: r.ID()}
		fields := r.Take(3)
		if len(fields) != 3 || fields[2] > 3 {
			return false
		}
		card.Slot, card.Want = fields[0], fields[1]
		card.Attached, card.AvatarSet = fields[2]&1 != 0, fields[2]&2 != 0
		card.Order, card.Seq, card.Beat = r.Number(), r.Number(), r.Number()
		card.Body, card.Avatar = r.Blob(MaxProfile), r.Blob(MaxAvatarEnvelope)
		d.Cards = append(d.Cards, card)
	}
	for range r.Count(r.Remaining() / 18) {
		mail := meshMail{From: r.ID(), To: r.ID(), Seq: r.Number(), Body: r.Blob(MaxLetter)}
		if r.Failed() {
			return false
		}
		d.Mail = append(d.Mail, mail)
	}
	for range r.Count(r.Remaining() / 8) {
		d.Left = append(d.Left, r.ID())
	}
	for range r.Count(maxMembers) {
		d.Need = append(d.Need, r.ID())
	}
	return r.Done()
}
