package direct

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/rand"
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

var (
	errTCPFrame = errors.New("invalid TCP frame length")
	errTCPProof = errors.New("TCP peer authentication failed")
)

// Bind the proof to a single direction and ICE generation. Length-prefixed
// strings keep independent credentials and identities unambiguous.
func tcpProofAAD(network string, gen int, from, to, localUser, remoteUser string) string {
	w := meshWriter("losute/tcp-open/v1")
	w.str(network)
	w.number(uint64(gen))
	w.str(from)
	w.str(to)
	w.str(localUser)
	w.str(remoteUser)
	return string(w)
}

// Use the existing pair AEAD for a mutual challenge/response. A successful
// connect alone never nominates a path, even if the public port was reused.
func (c *tcpStream) authenticate(ctx context.Context, pair cipher.AEAD, initiator bool, tx, rx string) (time.Duration, error) {
	if pair == nil || tx == rx {
		return 0, errTCPProof
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	start := time.Now()
	if err := c.SetDeadline(start.Add(4 * time.Second)); err != nil {
		return 0, err
	}
	const size = 16
	var challenge [size]byte
	rand.Read(challenge[:])
	send := func(data []byte) error {
		_, err := c.Write(sealBinary(pair, tx, data))
		return err
	}
	receive := func(length int) ([]byte, error) {
		var data [128]byte
		n, err := c.Read(data[:])
		if err != nil {
			return nil, err
		}
		raw, ok := openBinary(pair, rx, data[:n])
		if !ok || len(raw) != length {
			return nil, errTCPProof
		}
		return raw, nil
	}
	if initiator {
		if err := send(challenge[:]); err != nil {
			return 0, err
		}
		reply, err := receive(size * 2)
		if err != nil {
			return 0, err
		}
		if !bytes.Equal(reply[:size], challenge[:]) {
			return 0, errTCPProof
		}
		if err := send(reply[size:]); err != nil {
			return 0, err
		}
	} else {
		hello, err := receive(size)
		if err != nil {
			return 0, err
		}
		start = time.Now()
		if err := send(append(hello, challenge[:]...)); err != nil {
			return 0, err
		}
		echo, err := receive(size)
		if err != nil {
			return 0, err
		}
		if !bytes.Equal(echo, challenge[:]) {
			return 0, errTCPProof
		}
	}
	if !stop() || ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return time.Since(start), c.SetDeadline(time.Time{})
}
