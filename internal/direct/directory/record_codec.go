package directory

import "losute/internal/direct/wire"

func writeRecord(w *wire.Encoder, rec Record) {
	var flags byte
	if rec.Attached {
		flags |= recFlagAttached
	}
	if rec.AvatarSet {
		flags |= recFlagAvatarSet
	}
	if rec.Full {
		flags |= recFlagFull
	}
	if len(rec.Body) > 0 {
		flags |= recFlagBody
	}
	if len(rec.Avatar) > 0 {
		flags |= recFlagAvatar
	}
	if len(rec.Letter) > 0 {
		flags |= recFlagLetter
	}
	if len(rec.Mail) > 0 {
		flags |= recFlagMail
	}
	w.ID(rec.ID)
	*w = append(*w, flags, rec.Slot, rec.Want)
	w.Number(rec.Seq)
	w.Number(rec.Beat)
	w.Number(rec.Cursor)
	w.Number(rec.Order)
	if flags&recFlagBody != 0 {
		w.Blob(rec.Body)
	}
	if flags&recFlagAvatar != 0 {
		w.Blob(rec.Avatar)
	}
	if flags&recFlagLetter != 0 {
		w.Blob(rec.Letter)
	}
	if flags&recFlagMail != 0 {
		w.Number(uint64(len(rec.Mail)))
		for id, body := range rec.Mail {
			w.ID(id)
			w.Blob(body)
		}
	}
}

func readRecord(r *wire.Decoder) Record {
	var rec Record
	rec.ID = r.ID()
	flags := r.Byte()
	rec.Slot = r.Byte()
	rec.Want = r.Byte()
	if r.Failed() || flags&^0x7f != 0 {
		r.Fail()
		return rec
	}
	rec.Attached = flags&recFlagAttached != 0
	rec.AvatarSet = flags&recFlagAvatarSet != 0
	rec.Full = flags&recFlagFull != 0
	rec.Seq = r.Number()
	rec.Beat = r.Number()
	rec.Cursor = r.Number()
	rec.Order = r.Number()
	if flags&recFlagBody != 0 {
		rec.Body = r.Blob(MaxProfile)
	}
	if flags&recFlagAvatar != 0 {
		rec.Avatar = r.Blob(MaxAvatarEnvelope)
	}
	if flags&recFlagLetter != 0 {
		rec.Letter = r.Blob(MaxLetter)
	}
	if flags&recFlagMail != 0 {
		nm := r.Count(MaxBatch)
		if nm == 0 || r.Failed() {
			r.Fail()
			return rec
		}
		rec.Mail = make(map[string][]byte, nm)
		for range nm {
			dst := r.ID()
			body := r.Blob(MaxLetter)
			if r.Failed() {
				return rec
			}
			if _, dup := rec.Mail[dst]; dup {
				r.Fail()
				return rec
			}
			rec.Mail[dst] = body
		}
	}
	return rec
}
