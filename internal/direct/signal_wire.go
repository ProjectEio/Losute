package direct

import (
	"crypto/cipher"

	"losute/pkg/route"
)

const (
	signalWireVersion = 1
	maxPathEntries    = route.MaxPaths
)

func (w *meshWriter) str(s string) {
	w.number(uint64(len(s)))
	*w = append(*w, s...)
}

func (r *meshReader) byte() byte {
	if len(r.data) == 0 {
		r.invalid = true
		return 0
	}
	b := r.data[0]
	r.data = r.data[1:]
	return b
}

func (r *meshReader) str(limit int) string {
	n := r.count(limit)
	if r.invalid {
		return ""
	}
	s := string(r.data[:n])
	r.data = r.data[n:]
	return s
}

func sealBinary(key cipher.AEAD, aad string, raw []byte) []byte {
	return key.Seal(nil, nil, raw, []byte(aad))
}

func openBinary(key cipher.AEAD, aad string, raw []byte) ([]byte, bool) {
	if key == nil || len(raw) > maxLetter {
		return nil, false
	}
	data, err := key.Open(nil, nil, raw, []byte(aad))
	return data, err == nil
}

const (
	recFlagAttached byte = 1 << iota
	recFlagAvatarSet
	recFlagFull
	recFlagBody
	recFlagAvatar
	recFlagLetter
	recFlagMail
)

func encodeSignalRequest(rec record) []byte {
	size := 32 + len(rec.Body) + len(rec.Avatar) + len(rec.Letter)
	for _, b := range rec.Mail {
		size += 16 + len(b)
	}
	w := make(meshWriter, 0, size)
	w = append(w, signalWireVersion)
	w.writeRecord(rec)
	return w
}

func decodeSignalRequest(raw []byte) (record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return record{}, false
	}
	r := meshReader{data: raw[1:]}
	rec := r.readRecord()
	if r.invalid || len(r.data) != 0 {
		return record{}, false
	}
	return rec, true
}

func encodeSignalResponse(records map[string]record) []byte {
	size := 8
	for _, rec := range records {
		size += 32 + len(rec.Body) + len(rec.Avatar) + len(rec.Letter)
	}
	w := make(meshWriter, 0, size)
	w = append(w, signalWireVersion)
	w.number(uint64(len(records)))
	for _, rec := range records {
		w.writeRecord(rec)
	}
	return w
}

func decodeSignalResponse(raw []byte) (map[string]record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return nil, false
	}
	r := meshReader{data: raw[1:]}
	n := r.count(maxMembers)
	if r.invalid {
		return nil, false
	}
	items := make(map[string]record, n)
	for range n {
		rec := r.readRecord()
		if r.invalid || len(rec.Mail) != 0 {
			return nil, false
		}
		if _, dup := items[rec.ID]; dup {
			return nil, false
		}
		items[rec.ID] = rec
	}
	if len(r.data) != 0 {
		return nil, false
	}
	return items, true
}
