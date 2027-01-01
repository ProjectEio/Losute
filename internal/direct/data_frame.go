package direct

import "losute/internal/direct/heartbeat"

const (
	kindPing   byte = 1
	kindPong   byte = 2
	kindData   byte = 3
	kindSync   byte = 4
	kindAck    byte = 5
	kindBye    byte = 6
	dataHeader      = 1 + 8 + 8 // kind, packet sequence and send time
)
const interval = heartbeat.Interval

func padPing(ping []byte, frameBytes int) []byte {
	if n := dataHeader + frameBytes - len(ping); n > 0 {
		ping = append(ping, make([]byte, n)...)
	}
	return ping
}

func pingAnnouncement(data []byte) []byte {
	if len(data) < 9+reportSize {
		return nil
	}
	raw := data[9+reportSize:]
	n := linkSize(raw)
	if n > len(raw) {
		return nil
	}
	return raw[:n]
}
