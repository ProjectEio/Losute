package direct

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/hex"
)

const relayEnvelope byte = 2

// A separate pair key lets a helper forward the sealed envelope without
// opening the application data. Room membership still trusts the invitation.
func (s *Session) derivePair(id string, raw []byte, salt string) cipher.AEAD {
	digest := sha256.Sum256(raw)
	if id != hex.EncodeToString(digest[:8]) {
		return nil
	}
	pub, err := ecdh.X25519().NewPublicKey(raw)
	if err != nil {
		return nil
	}
	secret, err := s.private.ECDH(pub)
	if err != nil {
		return nil
	}
	key, err := hkdf.Key(sha256.New, secret, []byte(salt), "losute/pair/v2", 32)
	if err != nil {
		return nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil
	}
	return aead
}

type replayWindow struct{ highest, mask uint64 }

func (w *replayWindow) accept(seq uint64) bool {
	if seq == 0 {
		return false
	}
	if seq > w.highest {
		w.mask <<= seq - w.highest
		w.highest = seq
	}
	gap := w.highest - seq
	if gap >= 64 || w.mask&(1<<gap) != 0 {
		return false
	}
	w.mask |= 1 << gap
	return true
}
