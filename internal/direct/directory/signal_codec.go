package directory

import "losute/internal/direct/wire"

const signalWireVersion = 1
const (
	recFlagAttached byte = 1 << iota
	recFlagAvatarSet
	recFlagFull
	recFlagBody
	recFlagAvatar
	recFlagLetter
	recFlagMail
)

func EncodeRequest(rec Record) []byte {
	size := 32 + len(rec.Body) + len(rec.Avatar) + len(rec.Letter)
	for _, b := range rec.Mail {
		size += 16 + len(b)
	}
	w := make(wire.Encoder, 0, size)
	w = append(w, signalWireVersion)
	writeRecord(&w, rec)
	return w
}

func DecodeRequest(raw []byte) (Record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return Record{}, false
	}
	r := wire.NewDecoder(raw[1:])
	rec := readRecord(&r)
	if !r.Done() {
		return Record{}, false
	}
	return rec, true
}

func EncodeResponse(records map[string]Record) []byte {
	size := 8
	for _, rec := range records {
		size += 32 + len(rec.Body) + len(rec.Avatar) + len(rec.Letter)
	}
	w := make(wire.Encoder, 0, size)
	w = append(w, signalWireVersion)
	w.Number(uint64(len(records)))
	for _, rec := range records {
		writeRecord(&w, rec)
	}
	return w
}

func DecodeResponse(raw []byte) (map[string]Record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return nil, false
	}
	r := wire.NewDecoder(raw[1:])
	n := r.Count(maxMembers)
	if r.Failed() {
		return nil, false
	}
	items := make(map[string]Record, n)
	for range n {
		rec := readRecord(&r)
		if r.Failed() || len(rec.Mail) != 0 {
			return nil, false
		}
		if _, dup := items[rec.ID]; dup {
			return nil, false
		}
		items[rec.ID] = rec
	}
	if !r.Done() {
		return nil, false
	}
	return items, true
}
