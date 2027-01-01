package direct

import (
	"errors"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// A full route table or directory chunk can exceed a small IPv4 MTU.
// Keep the control sequence independent from user data, congestion feedback
// and the peer-wide mesh transfer, which can move between transports.
func (l *livePath) writeControl(data []byte) error {
	if l.mtu.envelope == 0 {
		return l.write(data)
	}
	if len(data) <= l.mtu.limit()+route.ShardHeader+wire.DataHeader {
		err := l.write(data)
		if !errors.Is(err, errDatagramSize) {
			return err
		}
		l.reduceMTU(len(data), time.Now())
		if len(data) <= l.mtu.limit()+route.ShardHeader+wire.DataHeader {
			return nil // next heartbeat or mesh retry
		}
	}
	l.controlSeq++
	parts, err := route.SplitControl(l.controlSeq, data, l.mtu.limit())
	if err != nil {
		return err
	}
	for _, p := range parts {
		frame := append([]byte{wire.ControlShard}, p.Frame...)
		if err := l.write(frame); err != nil {
			if errors.Is(err, errDatagramSize) {
				l.reduceMTU(len(frame), time.Now())
				return nil
			}
			return err
		}
	}
	return nil
}

func (l *livePath) readControl(part []byte) []byte {
	if len(part) <= route.ShardHeader {
		return nil
	}
	if l.control == nil {
		l.control = new(route.Decoder)
	}
	data, _ := l.control.Push(part)
	if len(data) < 2 || len(data) > route.MaxPayload || (data[0] != wire.Ping && data[0] != wire.Sync) {
		return nil
	}
	return data
}
