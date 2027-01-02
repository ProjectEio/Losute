package event

import (
	"testing"
	"time"
)

func TestPhaseBoundary(t *testing.T) {
	var c Clock
	at := time.Unix(4, 0)
	var got string
	c.Add(at, func() {
		got += "a"
		c.Add(at, func() { got += "c" })
	})
	c.Add(at, func() { got += "b" })
	c.Add(at.Add(-time.Nanosecond), func() { got += "0" })
	c.RunBefore(at)
	if got != "0" {
		t.Fatalf("early event: %q", got)
	}
	c.RunBefore(time.Time{})
	if got != "0abc" {
		t.Fatalf("execution order: %q", got)
	}
}
