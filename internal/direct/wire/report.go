package wire

import (
	"encoding/binary"
	"math"

	"losute/pkg/route"
)

// Receive feedback, piggybacked on authenticated heartbeats.
// Rates are bytes/s. Queue, jitter and standing delay are tenths of a millisecond.
// Byte 14 carries an optional 1-byte log-encoded downstream relay bottleneck cap.
const ReportSize = 15

func AppendReport(b []byte, f route.Report) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(min(math.MaxUint32, max(0, f.Delivery))))
	b = binary.BigEndian.AppendUint16(b, uint16(min(65535, f.Queue*10)))
	b = binary.BigEndian.AppendUint16(b, uint16(min(65535, f.Jitter*10)))
	b = binary.BigEndian.AppendUint16(b, uint16(f.Loss*65535))
	b = append(b, byte(min(255, f.Burst)), byte(min(255, f.Reordered)))
	b = binary.BigEndian.AppendUint16(b, uint16(min(65535, max(0, f.Standing*10))))
	return append(b, route.EncodeRateCap(f.RelayCap))
}

func DecodeReport(b []byte) route.Report {
	return route.Report{
		Delivery: float64(binary.BigEndian.Uint32(b)),
		Queue:    float64(binary.BigEndian.Uint16(b[4:])) / 10,
		Jitter:   float64(binary.BigEndian.Uint16(b[6:])) / 10,
		Loss:     float64(binary.BigEndian.Uint16(b[8:])) / 65535,
		Burst:    int(b[10]), Reordered: int(b[11]),
		Standing: float64(binary.BigEndian.Uint16(b[12:])) / 10,
		RelayCap: route.DecodeRateCap(b[14]),
	}
}
