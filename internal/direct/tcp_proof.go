package direct

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"time"

	"losute/internal/direct/wire"
)

const challengeSize = 16

var errTCPProof = errors.New("TCP peer authentication failed")

// Bind the proof to one direction, generation and phase. Length-prefixed
// strings keep independent credentials and identities unambiguous.
func tcpProofAAD(network string, gen, phase int, from, to, localUser, remoteUser string) string {
	w := wire.Encoder("losute/tcp-open/v2")
	w.Text(network)
	w.Number(uint64(gen))
	w.Number(uint64(phase))
	w.Text(from)
	w.Text(to)
	w.Text(localUser)
	w.Text(remoteUser)
	return string(w)
}

type tcpProof struct {
	stream    *tcpStream
	pair      cipher.AEAD
	tx, rx    string
	challenge [challengeSize]byte
	sentAt    time.Time
}

// Both directions must confirm a fresh challenge before a stream can be used.
// The responder's RTT excludes the wait for the first frame.
func (c *tcpStream) authenticate(ctx context.Context, pair cipher.AEAD, initiator bool, tx, rx string) (time.Duration, error) {
	if pair == nil || tx == rx {
		return 0, errTCPProof
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	proof := tcpProof{stream: c, pair: pair, tx: tx, rx: rx, sentAt: time.Now()}
	if err := c.SetDeadline(proof.sentAt.Add(4 * time.Second)); err != nil {
		return 0, err
	}
	rand.Read(proof.challenge[:])
	var err error
	if initiator {
		err = proof.initiate()
	} else {
		err = proof.respond()
	}
	if err != nil {
		return 0, err
	}
	if !stop() || ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return time.Since(proof.sentAt), c.SetDeadline(time.Time{})
}

func (p *tcpProof) initiate() error {
	if err := p.send(p.challenge[:]); err != nil {
		return err
	}
	reply, err := p.receive(2 * challengeSize)
	if err != nil {
		return err
	}
	if !bytes.Equal(reply[:challengeSize], p.challenge[:]) {
		return errTCPProof
	}
	return p.send(reply[challengeSize:])
}

func (p *tcpProof) respond() error {
	hello, err := p.receive(challengeSize)
	if err != nil {
		return err
	}
	p.sentAt = time.Now()
	if err := p.send(append(hello, p.challenge[:]...)); err != nil {
		return err
	}
	echo, err := p.receive(challengeSize)
	if err != nil {
		return err
	}
	if !bytes.Equal(echo, p.challenge[:]) {
		return errTCPProof
	}
	return nil
}

func (p *tcpProof) send(data []byte) error {
	_, err := p.stream.Write(sealBinary(p.pair, p.tx, data))
	return err
}

func (p *tcpProof) receive(length int) ([]byte, error) {
	var frame [128]byte
	n, err := p.stream.Read(frame[:])
	if err != nil {
		return nil, err
	}
	raw, ok := openBinary(p.pair, p.rx, frame[:n])
	if !ok || len(raw) != length {
		return nil, errTCPProof
	}
	return raw, nil
}
