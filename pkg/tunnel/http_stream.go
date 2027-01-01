package tunnel

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
)

type httpStream struct {
	net.Conn
	peer   uint32
	window uint32
	packet uint32
	credit atomic.Uint32
	wake   chan struct{}
	finish sync.Once
	exited atomic.Bool
	done   chan struct{}
}

func (s *httpStream) close() {
	_ = s.Close()
	close(s.done)
}

func (s *httpStream) addCredit(bytes uint32) {
	s.credit.Add(bytes)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (r *relay) finishStream(s *httpStream) {
	s.finish.Do(func() { _ = r.reply(msgChannelClose, s.peer) })
}

func (r *relay) open(ctx context.Context, b []byte, id uint32, full bool) (*httpStream, error) {
	var request struct {
		Kind                 string `sshtype:"90"`
		Peer, Window, Packet uint32
		Details              []byte `ssh:"rest"`
	}
	if ssh.Unmarshal(b, &request) != nil {
		return nil, errRelay
	}
	var forward struct {
		Host       string
		Port       uint32
		Origin     string
		SourcePort uint32
		Token      string
		Encrypted  bool
	}
	reject := func() (*httpStream, error) { return nil, r.reply(msgOpenFailed, request.Peer, 1, 0, 0) }
	if full || request.Kind != "forwarded-tcpip" || request.Packet == 0 || ssh.Unmarshal(request.Details, &forward) != nil || forward.Port != r.port || forward.Encrypted {
		return reject()
	}
	// Do not trust any host or port supplied by the remote channel.
	d := net.Dialer{Timeout: time.Second}
	c, err := d.DialContext(ctx, "tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(int(r.port))))
	if err != nil {
		return reject()
	}
	confirmation := struct {
		Peer                  uint32 `sshtype:"91"`
		Local, Window, Packet uint32
		Encrypted             bool
	}{request.Peer, id, 256 << 10, chunkSize, false}
	if err = r.send(ssh.Marshal(confirmation)); err != nil {
		c.Close()
		return nil, err
	}
	s := &httpStream{Conn: c, peer: request.Peer, window: request.Window, packet: min(chunkSize, request.Packet), wake: make(chan struct{}, 1), done: make(chan struct{})}
	go r.respond(s)
	return s, nil
}

// Received window adjustments may cover several packets. Never exceed the
// relay's per-channel credit, even for a large membership snapshot.
func (r *relay) respond(s *httpStream) {
	defer func() {
		s.exited.Store(true)
		_ = s.Close()
		r.finishStream(s)
	}()
	buf := make([]byte, 9+s.packet)
	buf[0] = msgChannelData
	binary.BigEndian.PutUint32(buf[1:], s.peer)
	for {
		for s.window == 0 {
			select {
			case <-s.done:
				return
			case <-s.wake:
				s.window = s.credit.Swap(0)
			}
		}
		n, err := s.Read(buf[9 : 9+min(s.window, s.packet)])
		if n > 0 {
			binary.BigEndian.PutUint32(buf[5:], uint32(n))
			if r.send(buf[:9+n]) != nil {
				return
			}
			s.window -= uint32(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				_ = r.reply(msgChannelEOF, s.peer)
			}
			return
		}
	}
}
