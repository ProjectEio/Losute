package direct

func (w *meshWriter) writeRecord(rec record) {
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
	w.id(rec.ID)
	*w = append(*w, flags, rec.Slot, rec.Want)
	w.number(rec.Seq)
	w.number(rec.Beat)
	w.number(rec.Cursor)
	w.number(rec.Order)
	if flags&recFlagBody != 0 {
		w.blob(rec.Body)
	}
	if flags&recFlagAvatar != 0 {
		w.blob(rec.Avatar)
	}
	if flags&recFlagLetter != 0 {
		w.blob(rec.Letter)
	}
	if flags&recFlagMail != 0 {
		w.number(uint64(len(rec.Mail)))
		for id, body := range rec.Mail {
			w.id(id)
			w.blob(body)
		}
	}
}

func (r *meshReader) readRecord() record {
	var rec record
	rec.ID = r.id()
	flags := r.byte()
	rec.Slot = r.byte()
	rec.Want = r.byte()
	if r.invalid || flags&^0x7f != 0 {
		r.invalid = true
		return rec
	}
	rec.Attached = flags&recFlagAttached != 0
	rec.AvatarSet = flags&recFlagAvatarSet != 0
	rec.Full = flags&recFlagFull != 0
	rec.Seq = r.number()
	rec.Beat = r.number()
	rec.Cursor = r.number()
	rec.Order = r.number()
	if flags&recFlagBody != 0 {
		rec.Body = r.blob(maxProfile)
	}
	if flags&recFlagAvatar != 0 {
		rec.Avatar = r.blob(maxAvatarEnvelope)
	}
	if flags&recFlagLetter != 0 {
		rec.Letter = r.blob(maxLetter)
	}
	if flags&recFlagMail != 0 {
		nm := r.count(maxBatch)
		if nm == 0 || r.invalid {
			r.invalid = true
			return rec
		}
		rec.Mail = make(map[string][]byte, nm)
		for range nm {
			dst := r.id()
			body := r.blob(maxLetter)
			if r.invalid {
				return rec
			}
			if _, dup := rec.Mail[dst]; dup {
				r.invalid = true
				return rec
			}
			rec.Mail[dst] = body
		}
	}
	return rec
}
