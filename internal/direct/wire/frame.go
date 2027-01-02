// Package wire defines the authenticated data link frame layout.
package wire

const (
	GapSize            = 1 + 8 + 1
	RepairHeader       = 1 + 8
	Ping          byte = 1
	Pong          byte = 2
	Data          byte = 3
	Sync          byte = 4
	Ack           byte = 5
	Bye           byte = 6
	PathChallenge byte = 7
	PathResponse  byte = 8
	MTUProbe      byte = 9
	MTUAck        byte = 10
	ControlShard  byte = 11
	StreamGap     byte = 12
	StreamRepair  byte = 13
	StreamData    byte = 14        // Data layout, with a short-lived repair history on the sender
	MTUHeader          = 1 + 2 + 8 // kind, plaintext length and random token
	PathProofSize      = 1 + 16
	DataHeader         = 1 + 8 + 8 // kind, packet sequence and send time
)

func PadPing(ping []byte, frameBytes int) []byte {
	if n := DataHeader + frameBytes - len(ping); n > 0 {
		ping = append(ping, make([]byte, n)...)
	}
	return ping
}

func PingAnnouncement(data []byte) []byte {
	if len(data) < 9+ReportSize {
		return nil
	}
	raw := data[9+ReportSize:]
	n := linkSize(raw)
	if n > len(raw) {
		return nil
	}
	return raw[:n]
}
