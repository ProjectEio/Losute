package direct

import (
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
	frame [maxTCPPacket + 2]byte
}

func (c *tcpStream) Read(p []byte) (int, error) {
	var header [2]byte
	if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
		return 0, err
	}
	n := int(binary.BigEndian.Uint16(header[:]))
	if n == 0 || n > maxTCPPacket || n > len(p) {
		return 0, errTCPFrame
	}
	return io.ReadFull(c.Conn, p[:n])
}

func (c *tcpStream) Write(p []byte) (int, error) {
	if len(p) == 0 || len(p) > maxTCPPacket {
		return 0, errTCPFrame
	}
	if err := c.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return 0, err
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
