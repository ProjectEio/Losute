package wire

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"losute/pkg/route"
)

func TestDeliveryReport(t *testing.T) {
	for _, rate := range []float64{0, 102400, float64(math.MaxUint32) + 1} {
		want := route.Report{Delivery: rate, Queue: 2.5, Standing: 1.3, RelayCap: route.DecodeRateCap(route.EncodeRateCap(625000)), Jitter: 1.1, Burst: 3, Reordered: 7}
		frame := AppendReport(nil, want)
		want.Delivery = min(rate, math.MaxUint32)
		if len(frame) != ReportSize || DecodeReport(frame) != want {
			t.Fatal(rate, frame)
		}
	}
}

func TestPaddedHealthPing(t *testing.T) {
	for _, entries := range []int{0, 1, 2, 24, 253} {
		for _, size := range []int{0, 15, 333, 1150} {
			prefix := make([]byte, 9+ReportSize)
			links := make([]byte, 9+route.TableSize(byte(entries)))
			links[8], links[9] = FullTable, byte(entries)
			ping := PadPing(append(prefix, links...), size)
			if !bytes.Equal(PingAnnouncement(ping), links) || len(ping) < DataHeader+size {
				t.Fatal(entries, size)
			}
			if len(PingAnnouncement(ping[:len(prefix)+len(links)-1])) != 0 {
				t.Fatal("truncated table")
			}
		}
	}
}

func TestDecodeLinksRequiresExactFrame(t *testing.T) {
	header := append(binary.BigEndian.AppendUint64(nil, 9), RetainTable|RequestTable)
	frame := binary.BigEndian.AppendUint64(header, 7)
	update, ok := DecodeLinks(frame)
	if !ok || update.Kind != RetainTable || !update.Refresh || update.Seq != 9 || update.Base != 7 || len(update.Payload) != 0 {
		t.Fatalf("unexpected retained table %+v", update)
	}
	unknown := append(binary.BigEndian.AppendUint64(nil, 9), RetainTable|1)
	for _, bad := range [][]byte{nil, frame[:len(frame)-1], append(frame, 0), binary.BigEndian.AppendUint64(unknown, 7)} {
		if _, ok := DecodeLinks(bad); ok {
			t.Fatalf("accepted malformed announcement %x", bad)
		}
	}
}
