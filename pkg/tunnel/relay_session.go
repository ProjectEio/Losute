package tunnel

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"time"

	"golang.org/x/crypto/ssh"
)

// SSH messages carried inside the authenticated Dev Tunnels connection.
const (
	msgDisconnect    = 1
	msgIgnore        = 2
	msgDebug         = 4
	msgExtInfo       = 7
	msgGlobalRequest = 80
	msgRequestOK     = 81
	msgRequestFailed = 82
	msgChannelOpen   = 90
	msgOpenFailed    = 92
	msgWindowAdjust  = 93
	msgChannelData   = 94
	msgChannelEOF    = 96
	msgChannelClose  = 97

	maxStreams = 512
)

// The reader owns the channel table. Each response writer only touches
// the stream it was given and signals completion through exited.
type relaySession struct {
	*relay
	streams map[uint32]*httpStream
	next    uint32
}

func (r *relay) serve(ctx context.Context) error {
	session := relaySession{relay: r, streams: make(map[uint32]*httpStream)}
	defer func() {
		for _, stream := range session.streams {
			stream.close()
		}
	}()
	for {
		frame, err := r.receive()
		if err != nil {
			return err
		}
		if err := session.dispatch(ctx, frame); err != nil {
			return err
		}
	}
}

func (s *relaySession) dispatch(ctx context.Context, frame []byte) error {
	switch frame[0] {
	case msgDisconnect:
		return io.EOF
	case msgIgnore, msgDebug, msgExtInfo:
		return nil
	case msgGlobalRequest:
		return s.rejectRequest(frame)
	case msgChannelOpen:
		return s.openStream(ctx, frame)
	}
	if len(frame) < 5 {
		return errRelay
	}
	id := binary.BigEndian.Uint32(frame[1:])
	stream := s.streams[id]
	if stream == nil {
		return nil // A close can race a final window update.
	}
	payload := frame[5:]
	switch frame[0] {
	case msgWindowAdjust:
		if len(payload) != 4 {
			return errRelay
		}
		stream.addCredit(binary.BigEndian.Uint32(payload))
	case msgChannelData:
		return s.writeData(id, stream, payload)
	case msgChannelEOF:
		if tcp, ok := stream.Conn.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
	case msgChannelClose:
		s.closeStream(id, stream)
	}
	return nil
}

func (r *relay) rejectRequest(frame []byte) error {
	var request struct {
		Name  string `sshtype:"80"`
		Reply bool
		Extra []byte `ssh:"rest"`
	}
	if ssh.Unmarshal(frame, &request) != nil {
		return errRelay
	}
	if request.Reply {
		return r.reply(msgRequestFailed)
	}
	return nil
}

func (s *relaySession) openStream(ctx context.Context, frame []byte) error {
	if len(s.streams) >= maxStreams {
		for id, stream := range s.streams {
			if stream.exited.Load() {
				delete(s.streams, id)
			}
		}
	}
	stream, err := s.open(ctx, frame, s.next, len(s.streams) >= maxStreams)
	if err != nil || stream == nil {
		return err
	}
	s.streams[s.next] = stream
	s.next++
	return nil
}

func (s *relaySession) writeData(id uint32, stream *httpStream, payload []byte) error {
	if len(payload) < 4 || len(payload)-4 > chunkSize {
		return errRelay
	}
	data := payload[4:]
	if uint32(len(data)) != binary.BigEndian.Uint32(payload) {
		return errRelay
	}
	_ = stream.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := stream.Write(data); err == nil {
		return s.reply(msgWindowAdjust, stream.peer, uint32(len(data)))
	}
	// A local HTTP write failure ends this stream only. Keep the relay alive.
	s.closeStream(id, stream)
	return nil
}

func (s *relaySession) closeStream(id uint32, stream *httpStream) {
	stream.close()
	delete(s.streams, id)
	s.finishStream(stream)
}
