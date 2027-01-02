package wire

import (
	"bytes"
	"testing"
)

func TestDirectoryFrameLayout(t *testing.T) {
	const id = 0x0102030405060708
	buf := make([]byte, SyncHeader+1)
	PutSyncHeader(buf, id, 1, 3)
	buf[SyncHeader] = 42
	if !bytes.Equal(buf, []byte{Sync, 1, 2, 3, 4, 5, 6, 7, 8, 0, 1, 0, 3, 42}) || SyncCount(buf) != 3 {
		t.Fatalf("sync header: %x", buf)
	}
	ack := AckSync(buf)
	seq, i := SyncPosition(ack)
	if seq != id || i != 1 || ack[0] != Ack || len(ack) != 11 || cap(ack) != len(ack) || buf[SyncHeader] != 42 {
		t.Fatalf("acknowledgement: %x", ack)
	}
}
