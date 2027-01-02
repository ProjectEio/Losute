package directory

import (
	"bytes"
	"sync"
	"time"

	"losute/internal/direct/wire"
)

// A single bounded transfer per direction and neighbor, independent of the
// number of transports. Sequence 1 is the optional inventory. Transfers
// have their own sequence so a repair never moves the directory cursor.
const (
	meshChunk    = 980
	MaxFrameSize = meshChunk + wire.SyncHeader
	meshWindow   = 12
	maxFragments = 144
	meshRetry    = 400 * time.Millisecond
)

// Link synchronizes a single neighbor across all of its transports.
// Its zero value is ready to use.
type Link struct {
	mu                                 sync.Mutex
	cursor, end, tx, rx, done          uint64
	known                              map[string]uint64
	need, reply                        pendingIDs
	frames, parts                      [][]byte
	until                              []time.Time
	outstanding, next, credit, missing int
}

// Cursor reports the latest directory revision acknowledged by this neighbor.
func (m *Link) Cursor() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cursor
}

func (m *Link) prepare(h *Book, to string) bool {
	var d meshDelta
	end := m.cursor
	if m.tx == 0 {
		d.Have = h.inventory()
	}
	if len(d.Have) == 0 {
		if len(m.reply) != 0 {
			d = h.repair(to, m.reply)
		}
		if len(d.Cards) == 0 {
			d, end = h.changes(to, m.cursor, m.known)
		}
		for id := range m.need {
			d.Need = append(d.Need, id)
		}
		if len(d.Cards)+len(d.Mail)+len(d.Beats)+len(d.Left)+len(d.Need) == 0 {
			m.cursor = end
			m.known = nil
			return false
		}
	}
	data := d.encode()
	if len(data) > maxFragments*meshChunk {
		return false
	}
	n := (len(data) + meshChunk - 1) / meshChunk
	m.end = end
	m.tx++
	if len(d.Have) == 0 {
		m.tx = max(2, m.tx)
		clear(m.need)
	}
	m.outstanding, m.next = n, 0
	m.frames = make([][]byte, n)
	m.until = make([]time.Time, n)
	storage := make([]byte, len(data)+wire.SyncHeader*n)
	for i := range n {
		payload := min(meshChunk, len(data))
		size := wire.SyncHeader + payload
		f := storage[:size:size]
		wire.PutSyncHeader(f, m.tx, i, n)
		copy(f[wire.SyncHeader:], data)
		m.frames[i] = f
		data, storage = data[payload:], storage[size:]
	}
	return true
}

// Active data flows leave fewer slots for background profile synchronization.
type meshBudget struct{ burst, credit int }

func syncBudget(busy bool) meshBudget {
	if busy {
		return meshBudget{burst: 3}
	}
	return meshBudget{burst: meshWindow, credit: 2 * meshWindow}
}

func (m *Link) Send(h *Book, to string, now time.Time, busy bool) [][]byte {
	budget := syncBudget(busy)
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.frames) == 0 && !m.prepare(h, to) {
		return nil
	}
	m.credit = budget.credit
	var frames [][]byte
	for i, f := range m.frames {
		if f == nil || now.Before(m.until[i]) {
			continue
		}
		m.until[i] = now.Add(meshRetry)
		m.next = max(m.next, i+1)
		frames = append(frames, f)
		if len(frames) == budget.burst {
			break
		}
	}
	return frames
}

// Each ACK can refill one slot without waiting for another heartbeat.
func (m *Link) Confirm(f []byte, now time.Time) []byte {
	if len(f) != wire.SyncAckSize || f[0] != wire.Ack {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seq, i := wire.SyncPosition(f)
	if seq != m.tx || i >= m.next || m.frames[i] == nil {
		return nil
	}
	m.frames[i] = nil
	m.outstanding--
	if m.outstanding == 0 {
		m.cursor = m.end
		m.frames, m.until = nil, nil
		m.next = 0
		return nil
	}
	if m.credit == 0 || m.next >= len(m.frames) {
		return nil
	}
	j := m.next
	m.next++
	m.credit--
	m.until[j] = now.Add(meshRetry)
	return m.frames[j]
}

// Receive retains the immutable payload until the page completes. It
// returns true for accepted fragments and duplicates requiring an ACK.
func (m *Link) Receive(h *Book, from string, f []byte) bool {
	if len(f) <= wire.SyncHeader || len(f) > MaxFrameSize || f[0] != wire.Sync {
		return false
	}
	seq, i := wire.SyncPosition(f)
	n := wire.SyncCount(f)
	if seq == 0 || n > maxFragments || i >= n {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if seq <= m.done {
		return true
	}
	if seq > m.rx {
		m.rx = seq
		m.parts = make([][]byte, n)
		m.missing = n
	}
	if seq != m.rx || len(m.parts) != n {
		return false
	}
	if m.parts[i] == nil {
		m.parts[i] = f[wire.SyncHeader:]
		m.missing--
	}
	if m.missing != 0 {
		return true
	}
	data := bytes.Join(m.parts, nil)
	m.done = seq
	m.parts = nil
	var d meshDelta
	if !d.decode(data, seq == 1) {
		return true
	}
	if seq == 1 {
		m.known = d.Have
		return true
	}
	for _, id := range d.Need {
		m.reply.add(id)
	}
	h.merge(from, d, &m.need)
	return true
}
