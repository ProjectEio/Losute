package vnet

import (
	"encoding/binary"
	"testing"
)

func TestTCPPayload(t *testing.T) {
	s := make(Segment, 1+24+8)
	s[0], s[13], s[14] = tcp, 6<<4, 0x18
	binary.BigEndian.PutUint32(s[5:], 0xfffffffc)
	if start, n := s.TCPPayload(); start != 0xfffffffc || n != 8 {
		t.Fatal("options counted as payload", start, n)
	}
	for _, size := range []int{0, 1, 20, 21, 25} {
		if _, n := s[:size].TCPPayload(); n != 0 {
			t.Fatal("accepted empty or truncated payload", size)
		}
	}
	for _, flag := range []byte{1, 2, 4} {
		s[14] = flag
		if _, n := s.TCPPayload(); n != 0 {
			t.Fatal("accepted TCP control flag", flag)
		}
	}
	s[13], s[14] = 4<<4, 0
	if _, n := s.TCPPayload(); n != 0 {
		t.Fatal("invalid TCP header length")
	}
}
