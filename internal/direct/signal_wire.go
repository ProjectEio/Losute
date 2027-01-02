package direct

import (
	"crypto/cipher"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const (
	signalWireVersion = 1
	maxPathEntries    = route.MaxPaths
)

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
	w := make(wire.Encoder, 0, size)
	w = append(w, signalWireVersion)
	writeRecord(&w, rec)
	return w
}

func decodeSignalRequest(raw []byte) (record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return record{}, false
	}
	r := wire.NewDecoder(raw[1:])
	rec := readRecord(&r)
	if !r.Done() {
		return record{}, false
	}
	return rec, true
}

func encodeSignalResponse(records map[string]record) []byte {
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

func decodeSignalResponse(raw []byte) (map[string]record, bool) {
	if len(raw) < 1 || raw[0] != signalWireVersion {
		return nil, false
	}
	r := wire.NewDecoder(raw[1:])
	n := r.Count(maxMembers)
	if r.Failed() {
		return nil, false
	}
	items := make(map[string]record, n)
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
