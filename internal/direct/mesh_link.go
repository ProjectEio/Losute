package direct

import (
	"bytes"
	"encoding/binary"
	"sync"
	"time"

	"losute/internal/direct/wire"
)

// A single bounded transfer per direction and neighbor, independent of the
// number of transports. Sequence 1 is the optional inventory. Transfers
// have their own sequence so a repair never moves the directory cursor.
const (
	meshChunk    = 980
	meshWindow   = 12
	maxFragments = 144
	meshRetry    = 400 * time.Millisecond
)

type meshLink struct {
	mu                                 sync.Mutex
	cursor, end, tx, rx, done          uint64
	known                              map[string]uint64
	need, reply                        pendingIDs
	frames, parts                      [][]byte
	until                              []time.Time
	outstanding, next, credit, missing int
}

func (m *meshLink) prepare(h *hub, to string) bool {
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
	storage := make([]byte, len(data)+13*n)
	for i := range n {
		size := 13 + min(meshChunk, len(data))
		f := storage[:size:size]
		f[0] = wire.Sync
		putFrame(f, m.tx, i, n)
		copy(f[13:], data)
		m.frames[i] = f
		data, storage = data[size-13:], storage[size:]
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

func (m *meshLink) send(h *hub, to string, now time.Time, budget meshBudget) [][]byte {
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
func (m *meshLink) confirm(f []byte, now time.Time) []byte {
	if len(f) != 11 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	seq, i := readFrame(f)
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

func (m *meshLink) receive(h *hub, from string, f []byte) bool {
	if len(f) <= 13 || len(f) > 13+meshChunk {
		return false
	}
	seq, i := readFrame(f)
	n := int(binary.BigEndian.Uint16(f[11:]))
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
		m.parts[i] = f[13:]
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

func putFrame(b []byte, seq uint64, i, n int) {
	binary.BigEndian.PutUint64(b[1:], seq)
	binary.BigEndian.PutUint16(b[9:], uint16(i))
	binary.BigEndian.PutUint16(b[11:], uint16(n))
}

func readFrame(f []byte) (uint64, int) {
	return binary.BigEndian.Uint64(f[1:]), int(binary.BigEndian.Uint16(f[9:]))
}
