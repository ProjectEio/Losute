package wire

import (
	"encoding/binary"

	"losute/pkg/route"
)

const (
	MaxMembers         = 254
	linkHeader         = 8 + 1          // sequence and flags
	linkReference      = linkHeader + 8 // retained table or delta base
	FullTable     byte = 0x80
	RetainTable   byte = 0x40
	RequestTable  byte = 0x20
	TableDelta    byte = 0x10
)

func linkSize(b []byte) int {
	if len(b) < linkHeader {
		return 0
	}
	switch b[linkHeader-1] &^ RequestTable {
	case RetainTable:
		return linkReference
	case FullTable:
		if len(b) > linkHeader && b[linkHeader] < MaxMembers {
			return linkHeader + route.TableSize(b[linkHeader])
		}
	case TableDelta:
		if len(b) > linkReference && b[linkReference] > 0 && b[linkReference] < MaxMembers {
			return linkReference + route.DeltaSize(b[linkReference])
		}
	}
	return 0
}

// The payload borrows the frame and is consumed before the next read.
type LinkUpdate struct {
	Seq, Base uint64
	Kind      byte
	Refresh   bool
	Payload   []byte
}

func DecodeLinks(frame []byte) (LinkUpdate, bool) {
	if len(frame) == 0 || len(frame) != linkSize(frame) {
		return LinkUpdate{}, false
	}
	flags := frame[linkHeader-1]
	update := LinkUpdate{
		Seq:     binary.BigEndian.Uint64(frame),
		Kind:    flags &^ RequestTable,
		Refresh: flags&RequestTable != 0,
		Payload: frame[linkHeader:],
	}
	if update.Kind == RetainTable || update.Kind == TableDelta {
		update.Base = binary.BigEndian.Uint64(update.Payload)
		update.Payload = frame[linkReference:]
	}
	return update, true
}
