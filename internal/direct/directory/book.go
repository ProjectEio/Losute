package directory

import (
	"errors"
	"hash/crc32"
	"sync"
	"time"
)

// A failed renewal needs registration. A full roster cannot admit a new ID.
var (
	ErrExpired = errors.New("成员租期已过，重新注册")
	ErrFull    = errors.New("房间已满")
	ErrInvalid = errors.New("无效的成员请求")
)

type letter struct {
	seq      uint64
	via      string
	revision uint64
	body     []byte
}

type Book struct {
	self             string
	gone             map[string]departure
	routes           map[string]string
	mu               sync.Mutex
	records          map[string]Record
	membership       chan<- struct{}
	occupied         [256]bool
	inbox            map[string]map[string]letter
	revision, roster uint64
	sweep            time.Time
}

func (h *Book) remove(id string) {
	r, ok := h.records[id]
	if !ok {
		return
	}
	delete(h.records, id)
	h.occupied[r.Slot] = false
	delete(h.inbox, id)
	delete(h.routes, id)
	for _, box := range h.inbox {
		delete(box, id)
	}
	h.revision++
	h.roster = h.revision
	h.changed()
}

func (h *Book) reserve(want byte, id string) byte {
	if want == 0 || want > maxMembers {
		want = byte(crc32.ChecksumIEEE([]byte(id))%maxMembers + 1)
	}
	for h.occupied[want] {
		want = want%maxMembers + 1
	}
	h.occupied[want] = true
	return want
}

// Each request owns its reply map. Version counters and immutable
// ciphertext are shared between invitation and mesh updates.
func (h *Book) Update(in Record) (map[string]Record, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	h.expire(now)
	if len(in.Body) == 0 && in.Cursor == 0 {
		h.forget(in.ID)
		return map[string]Record{}, nil
	}
	r, known := h.records[in.ID]
	if !known {
		if in.Cursor != 0 {
			return nil, ErrExpired
		}
		if len(h.records) >= maxMembers {
			return nil, ErrFull
		}
		h.revision++
		h.roster = h.revision
		slot := h.reserve(in.Want, in.ID)
		r = Record{ID: in.ID, Slot: slot, Want: slot, Order: h.revision}
		h.changed()
	}
	if len(in.Body) > 0 {
		h.revision++
		r.revision, r.Body, r.Seq, r.Attached = h.revision, in.Body, in.Seq, in.Attached
		r.setAvatar(in, h.revision)
	}
	if in.Seq > r.Beat && now.Sub(r.beatAt) > 3*time.Second {
		h.revision++
		r.Beat, r.beatAt, r.pulse = in.Seq, now, h.revision
	}
	r.seen = now
	h.records[in.ID] = r
	for dst, body := range in.Mail {
		h.storeLetter(meshMail{From: in.ID, To: dst, Seq: in.Seq, Body: body}, "", nil)
	}
	return h.snapshot(r, in.Cursor, known), nil
}

func (h *Book) expire(now time.Time) {
	if now.Before(h.sweep) {
		return
	}
	h.sweep = now.Add(time.Second)
	for id, d := range h.gone {
		if !now.Before(d.until) {
			delete(h.gone, id)
		}
	}
	for id, rec := range h.records {
		if id != h.self && now.Sub(rec.seen) > Lease {
			h.remove(id)
		}
	}
}

// Each address pair has one replaceable, sequenced ICE snapshot. A relay
// can forward it without opening the sender's encrypted description.
func (h *Book) storeLetter(msg meshMail, via string, need *pendingIDs) {
	if msg.From == msg.To || msg.Seq == 0 || len(msg.Body) == 0 || len(msg.Body) > MaxLetter {
		return
	}
	if h.records[msg.To].ID == "" || h.records[msg.From].ID == "" {
		// A forwarded offer can overtake either card after a lease expires.
		// Never retain ciphertext for an unknown or departed identity.
		if need != nil {
			h.requestMissing(need, msg.From)
			h.requestMissing(need, msg.To)
		}
		return
	}
	box := h.inbox[msg.To]
	if msg.Seq <= box[msg.From].seq {
		return
	}
	if box == nil {
		box = make(map[string]letter)
		h.inbox[msg.To] = box
	}
	h.revision++
	box[msg.From] = letter{seq: msg.Seq, revision: h.revision, body: msg.Body, via: via}
	if msg.To == h.self {
		h.changed()
	}
}

func (h *Book) snapshot(r Record, cursor uint64, known bool) map[string]Record {
	full := !known || cursor < h.roster || cursor > h.revision
	size := 1
	if full {
		size = len(h.records)
	}
	out := make(map[string]Record, size)
	out[r.ID] = Record{ID: r.ID, Cursor: h.revision, Slot: r.Slot, Order: r.Order, Full: full}
	if !full && cursor == h.revision {
		return out
	}
	inbox := h.inbox[r.ID]
	resuming := known && cursor > 0 && cursor <= h.revision
	for id, src := range h.records {
		if id == r.ID {
			continue
		}
		msg := inbox[id]
		// A roster revision alone does not invalidate an applied offer.
		// Replay it on registration, cursor reset or a new sender card.
		if !resuming || src.revision > cursor || msg.revision > cursor {
			src.Letter = msg.body
		} else if !full {
			continue
		}
		if resuming && cursor >= src.avatarRevision {
			src.Avatar = nil
			src.AvatarSet = false
		}
		out[id] = src
	}
	return out
}

func (h *Book) changed() {
	select {
	case h.membership <- struct{}{}:
	default:
	}
}

// Size returns the current membership count and publication cursor together.
func (h *Book) Size() (int, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.records), h.revision
}

// Admit validates an external request. A neighbor cannot update our own seat.
func (h *Book) Admit(in Record) (map[string]Record, error) {
	if in.ID == h.self || !in.ValidRequest() {
		return nil, ErrInvalid
	}
	return h.Update(in)
}

// Expire evicts stale members without publishing explicit departures.
func (h *Book) Expire(now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.expire(now)
}
