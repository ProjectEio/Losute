// Package event provides the deterministic clock for packet simulations.
package event

import (
	"container/heap"
	"time"
)

// A timestamp and an insertion index form a total order, including when
// multiple flows enqueue on the same physical FIFO at one clock tick.
type event struct {
	at    time.Time
	order uint64
	fn    func()
}

type queue struct {
	events []event
	order  uint64
}

func (c *queue) Len() int { return len(c.events) }

func (c *queue) Less(i, j int) bool {
	a, b := c.events[i], c.events[j]
	return a.at.Before(b.at) || a.at.Equal(b.at) && a.order < b.order
}

func (c *queue) Swap(i, j int) { c.events[i], c.events[j] = c.events[j], c.events[i] }

func (c *queue) Push(v any) { c.events = append(c.events, v.(event)) }

func (c *queue) Pop() any {
	i := len(c.events) - 1
	ev := c.events[i]
	c.events[i] = event{}
	c.events = c.events[:i]
	return ev
}

// Clock executes callbacks in timestamp order. Its zero value is ready to use.
type Clock struct{ pending queue }

func (c *Clock) Add(at time.Time, fn func()) {
	c.pending.order++
	heap.Push(&c.pending, event{at, c.pending.order, fn})
}

// RunBefore leaves events exactly at the boundary for the next phase.
// A zero limit drains the queue, including events scheduled by callbacks.
func (c *Clock) RunBefore(limit time.Time) {
	q := &c.pending
	for q.Len() > 0 && (limit.IsZero() || q.events[0].at.Before(limit)) {
		heap.Pop(q).(event).fn()
	}
}
