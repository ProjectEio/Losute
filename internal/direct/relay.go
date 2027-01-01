package direct

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"time"

	"losute/pkg/route"
)

const (
	relayEnvelope byte = 2
	routeTTL           = 8 * interval
)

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

// All transports for a peer update the same sequenced routing table.
type announcement struct {
	tableAt            time.Time
	tableSeq, expected uint64
	refresh            bool
	missing            targets
	seq                uint64
	at                 time.Time
	paths              []learnedPath
	tree               *route.Tree
}

func (s *Session) appendLinks(buf []byte, to *peer, now time.Time) []byte {
	s.advertSeq++
	out := binary.BigEndian.AppendUint64(buf, s.advertSeq)
	var flags byte
	if to.advert.refresh {
		flags |= refreshFlag
	}
	return s.appendTable(append(out, flags), to, now)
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
