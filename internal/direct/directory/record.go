package directory

import (
	"encoding/hex"
	"time"

	"losute/internal/direct/wire"
	"losute/internal/profile"
)

const (
	maxMembers        = wire.MaxMembers
	MeshSize          = 6
	Lease             = 15 * time.Second
	MaxLetter         = 64 << 10
	MaxProfile        = 2048
	MaxAvatarEnvelope = profile.MaxBytes + 32

	// Up to four 64-bit counters, the assigned and preferred slots, identity, flags and lengths.
	maxRecordHeader   = 64
	MaxSignalRequest  = 1 << 20
	MaxBatch          = (MaxSignalRequest - maxRecordHeader - MaxProfile - MaxAvatarEnvelope) / (8 + 3 + MaxLetter)
	MaxSignalResponse = 3 + maxMembers*(maxRecordHeader+MaxProfile+MaxAvatarEnvelope+MaxLetter)
)

// A zero cursor starts a registration. Later updates contain only changed
// member data and ICE letters addressed to individual recipients.
type Record struct {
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

func (r Record) ValidCard() bool {
	if len(r.ID) != 16 || r.Seq == 0 || r.Order == 0 || r.Slot == 0 || r.Slot > maxMembers {
		return false
	}
	if len(r.Body) == 0 || len(r.Body) > MaxProfile || len(r.Avatar) > MaxAvatarEnvelope {
		return false
	}
	_, err := hex.DecodeString(r.ID)
	return err == nil
}

// Strip inbox contents and local revision counters before replication.
func (r Record) Card() Record {
	return Record{
		ID: r.ID, Seq: r.Seq, Beat: r.Beat, Attached: r.Attached,
		Slot: r.Slot, Want: r.Want, Order: r.Order,
		Body: r.Body, Avatar: r.Avatar, AvatarSet: r.AvatarSet,
	}
}

func (r Record) ValidRequest() bool {
	// Only the invitation endpoint may assign slots and issue addressed replies.
	if r.Beat != 0 || r.Slot != 0 || r.Order != 0 || r.Full || len(r.Letter) != 0 {
		return false
	}
	if len(r.Body) > MaxProfile || len(r.Mail) > MaxBatch {
		return false
	}
	if r.AvatarSet && len(r.Body) == 0 || len(r.Avatar) != 0 && !r.AvatarSet || len(r.Avatar) > MaxAvatarEnvelope {
		return false
	}
	if r.Cursor == 0 && len(r.Body) == 0 {
		return len(r.Mail) == 0 // departure
	}
	if r.Seq == 0 {
		return false
	}
	for id, b := range r.Mail {
		if len(id) != 16 || len(b) == 0 || len(b) > MaxLetter || id == r.ID {
			return false
		}
		if _, err := hex.DecodeString(id); err != nil {
			return false
		}
	}
	return true
}

func (r *Record) setAvatar(src Record, revision uint64) {
	if src.AvatarSet {
		r.Avatar, r.AvatarSet, r.avatarRevision = src.Avatar, true, revision
	}
}
