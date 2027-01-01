package direct

import (
	"encoding/hex"
	"losute/internal/direct/wire"
	"time"

	"losute/internal/profile"
)

const (
	maxMembers        = wire.MaxMembers
	maxLetter         = 64 << 10
	maxProfile        = 2048
	maxAvatarEnvelope = profile.MaxBytes + 32

	// Up to four 64-bit counters, the assigned and preferred slots, identity, flags and lengths.
	maxRecordHeader   = 64
	maxSignalRequest  = 1 << 20
	maxBatch          = (maxSignalRequest - maxRecordHeader - maxProfile - maxAvatarEnvelope) / (8 + 3 + maxLetter)
	maxSignalResponse = 3 + maxMembers*(maxRecordHeader+maxProfile+maxAvatarEnvelope+maxLetter)
)

// A zero cursor starts a registration. Later updates contain only changed
// member data and ICE letters addressed to individual recipients.
type record struct {
	Attached       bool
	Seq            uint64
	Beat           uint64
	pulse          uint64
	via            string
	beatAt         time.Time
	AvatarSet      bool
	avatarRevision uint64
	Avatar         []byte
	ID             string
	Body           []byte
	Want           byte
	Mail           map[string][]byte
	Letter         []byte
	Cursor         uint64
	Full           bool
	Slot           byte
	Order          uint64
	seen           time.Time
	revision       uint64
}

func (r record) validCard() bool {
	if len(r.ID) != 16 || r.Seq == 0 || r.Order == 0 || r.Slot == 0 || r.Slot > maxMembers {
		return false
	}
	if len(r.Body) == 0 || len(r.Body) > maxProfile || len(r.Avatar) > maxAvatarEnvelope {
		return false
	}
	_, err := hex.DecodeString(r.ID)
	return err == nil
}

// Strip inbox contents and local revision counters before replication.
func (r record) card() record {
	return record{
		ID: r.ID, Seq: r.Seq, Beat: r.Beat, Attached: r.Attached,
		Slot: r.Slot, Want: r.Want, Order: r.Order,
		Body: r.Body, Avatar: r.Avatar, AvatarSet: r.AvatarSet,
	}
}

func (r record) valid() bool {
	// Only the invitation endpoint may assign slots and issue addressed replies.
	if r.Beat != 0 || r.Slot != 0 || r.Order != 0 || r.Full || len(r.Letter) != 0 {
		return false
	}
	if len(r.Body) > maxProfile || len(r.Mail) > maxBatch {
		return false
	}
	if r.AvatarSet && len(r.Body) == 0 || len(r.Avatar) != 0 && !r.AvatarSet || len(r.Avatar) > maxAvatarEnvelope {
		return false
	}
	if r.Cursor == 0 && len(r.Body) == 0 {
		return len(r.Mail) == 0 // departure
	}
	if r.Seq == 0 {
		return false
	}
	for id, b := range r.Mail {
		if len(id) != 16 || len(b) == 0 || len(b) > maxLetter || id == r.ID {
			return false
		}
		if _, err := hex.DecodeString(id); err != nil {
			return false
		}
	}
	return true
}

func (r *record) setAvatar(src record, revision uint64) {
	if src.AvatarSet {
		r.Avatar, r.AvatarSet, r.avatarRevision = src.Avatar, true, revision
	}
}
