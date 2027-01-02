package direct

import (
	"bufio"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"time"
)

// tcpStream supplies the packet boundaries that livePath expects. The length
// excludes its own two octets, as in RFC 4571. There is one writer per path.
const maxTCPPacket = 2048

type tcpStream struct {
	net.Conn
	reader       *bufio.Reader
	length       [2]byte
	frame        [maxTCPPacket + 2]byte
	deadlineNext time.Time
}

func (c *tcpStream) Read(p []byte) (int, error) {
	// Keep coalesced packets across reads, including the transition from
	// authentication to live data. Never wait for a second packet.
	if c.reader == nil {
		c.reader = bufio.NewReader(c.Conn)
	}
	if _, err := io.ReadFull(c.reader, c.length[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(c.length[:]))
	if n == 0 || n > maxTCPPacket || n > len(p) {
		return 0, errTCPFrame
	}
	return io.ReadFull(c.reader, p[:n])
}

func (c *tcpStream) Write(p []byte) (int, error) {
	if len(p) == 0 || len(p) > maxTCPPacket {
		return 0, errTCPFrame
	}
	if now := time.Now(); now.After(c.deadlineNext) {
		if err := c.SetWriteDeadline(now.Add(2 * time.Second)); err != nil {
			return 0, err
		}
		c.deadlineNext = now.Add(500 * time.Millisecond)
	}
	binary.BigEndian.PutUint16(c.frame[:], uint16(len(p)))
	copy(c.frame[2:], p)
	n, err := c.Conn.Write(c.frame[:len(p)+2])
	if err == nil && n != len(p)+2 {
		err = io.ErrShortWrite
	}
	return max(0, n-2), err
}

var errTCPFrame = errors.New("invalid TCP frame length")
