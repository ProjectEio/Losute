package tunnel

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

func (r *relay) serve(ctx context.Context) error {
	streams := make(map[uint32]*httpStream)
	defer func() {
		for _, s := range streams {
			s.close()
		}
	}()
	var next uint32
	for {
		b, err := r.receive()
		if err != nil {
			return err
		}
		switch b[0] {
		case 1:
			return io.EOF
		case 2, 4, 7:
			continue
		case 80:
			var request struct {
				Name  string `sshtype:"80"`
				Reply bool
				Extra []byte `ssh:"rest"`
			}
			if ssh.Unmarshal(b, &request) != nil {
				return errRelay
			}
			if request.Reply {
				if err = r.reply(82); err != nil {
					return err
				}
			}
			continue
		case 90:
			if len(streams) >= 512 {
				for k, st := range streams {
					if st.exited.Load() {
						delete(streams, k)
					}
				}
			}
			s, err := r.open(ctx, b, next, len(streams) >= 512)
			if err != nil {
				return err
			}
			if s != nil {
				streams[next] = s
				next++
			}
			continue
		}
		if len(b) < 5 {
			return errRelay
		}
		id := binary.BigEndian.Uint32(b[1:])
		s := streams[id]
		if s == nil {
			continue
		}
		switch b[0] {
		case 93:
			if len(b) != 9 {
				return errRelay
			}
			s.credit.Add(binary.BigEndian.Uint32(b[5:]))
			select {
			case s.wake <- struct{}{}:
			default:
			}
		case 94:
			if len(b) < 9 || len(b)-9 > chunkSize || uint32(len(b)-9) != binary.BigEndian.Uint32(b[5:]) {
				return errRelay
			}
			_ = s.SetWriteDeadline(time.Now().Add(time.Second))
			if _, werr := s.Write(b[9:]); werr != nil {
				s.close()
				delete(streams, id)
				r.finishStream(s)
			} else {
				err = r.reply(93, s.peer, uint32(len(b)-9))
			}
		case 96:
			if tcp, ok := s.Conn.(*net.TCPConn); ok {
				_ = tcp.CloseWrite()
			}
		case 97:
			s.close()
			delete(streams, id)
			r.finishStream(s)
		}
		if err != nil {
			return err
		}
	}
}
