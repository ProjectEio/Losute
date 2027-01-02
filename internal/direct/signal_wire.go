package direct

import (
	"crypto/cipher"

	"losute/internal/direct/directory"
	"losute/pkg/route"
)

const (
	maxPathEntries = route.MaxPaths
)

func sealBinary(key cipher.AEAD, aad string, raw []byte) []byte {
	return key.Seal(nil, nil, raw, []byte(aad))
}

func openBinary(key cipher.AEAD, aad string, raw []byte) ([]byte, bool) {
	if key == nil || len(raw) > directory.MaxLetter {
		return nil, false
	}
	data, err := key.Open(nil, nil, raw, []byte(aad))
	return data, err == nil
}
