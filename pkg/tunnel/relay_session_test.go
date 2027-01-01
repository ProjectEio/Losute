package tunnel

import (
	"errors"
	"io"
	"net"
	"testing"
)

func TestRelayRejectsMalformedFrames(t *testing.T) {
	s := relaySession{streams: map[uint32]*httpStream{0: {}}}
	for _, frame := range [][]byte{
		{msgGlobalRequest},
		{msgChannelOpen},
		{msgChannelClose, 0},
		{msgWindowAdjust, 0, 0, 0, 0, 1},
		{msgChannelData, 0, 0, 0, 0},
		{msgChannelData, 0, 0, 0, 0, 0, 0, 0, 2, 'x'},
	} {
		if err := s.dispatch(t.Context(), frame); !errors.Is(err, errRelay) {
			t.Errorf("frame %x: got %v, want invalid relay message", frame, err)
		}
	}
	if err := s.dispatch(t.Context(), []byte{msgDisconnect}); !errors.Is(err, io.EOF) {
		t.Fatalf("disconnect: %v", err)
	}
}

func TestRelayIsolatesFailedStream(t *testing.T) {
	local, remote := net.Pipe()
	remote.Close()
	failed := &httpStream{Conn: local, done: make(chan struct{})}
	failed.finish.Do(func() {}) // The response writer already sent channel close.
	live := &httpStream{wake: make(chan struct{}, 1)}
	s := relaySession{streams: map[uint32]*httpStream{1: failed, 2: live}}
	for _, frame := range [][]byte{
		{msgChannelData, 0, 0, 0, 1, 0, 0, 0, 1, 'x'},
		{msgWindowAdjust, 0, 0, 0, 1, 0, 0, 0, 7}, // Late credit for the closed stream.
		{msgWindowAdjust, 0, 0, 0, 2, 0, 0, 0, 3},
		{msgWindowAdjust, 0, 0, 0, 2, 0, 0, 0, 4},
	} {
		if err := s.dispatch(t.Context(), frame); err != nil {
			t.Fatalf("frame %x: %v", frame, err)
		}
	}
	if len(s.streams) != 1 || s.streams[2] != live || live.credit.Load() != 7 || len(live.wake) != 1 {
		t.Fatal("failed stream affected the live channel or lost credit")
	}
}
