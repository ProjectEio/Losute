package direct

import (
	"encoding/binary"
	"math"

	"losute/pkg/route"
)

// Receive feedback, piggybacked on authenticated direct probes.
// Rates are bytes/s. Queue/jitter are tenths of a millisecond.
const reportSize = 12

func appendReport(b []byte, f route.Report) []byte {
	b = binary.BigEndian.AppendUint32(b, uint32(min(math.MaxUint32, max(0, f.Delivery))))
	b = binary.BigEndian.AppendUint16(b, uint16(min(65535, f.Queue*10)))
	b = binary.BigEndian.AppendUint16(b, uint16(min(65535, f.Jitter*10)))
	b = binary.BigEndian.AppendUint16(b, uint16(f.Loss*65535))
	return append(b, byte(f.Burst), byte(min(255, f.Reordered)))
}
func decodeReport(b []byte) route.Report {
	return route.Report{
		Delivery: float64(binary.BigEndian.Uint32(b)),
		Queue:    float64(binary.BigEndian.Uint16(b[4:])) / 10,
		Jitter:   float64(binary.BigEndian.Uint16(b[6:])) / 10,
		Loss:     float64(binary.BigEndian.Uint16(b[8:])) / 65535,
		Burst:    int(b[10]), Reordered: int(b[11]),
	}
}
