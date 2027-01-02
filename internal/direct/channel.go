package direct

import (
	"context"
	"errors"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"

	"losute/internal/direct/directory"
	"losute/internal/direct/signaling"
)

var (
	errNoListener = errors.New("正在等待成员接管邀请入口")
	errSignaling  = errors.New("暂时无法连接信令服务器")
)

// Local membership and its ICE paths survive listener failures. During
// bootstrap only the authenticated broker may decide that a room is vacant.
func (i Invitation) exchange(ctx context.Context, rec directory.Record) (map[string]directory.Record, error) {
	if !i.provider.Public() {
		return signaling.ExchangeLocal(ctx, i.base, i.provider, i.token, rec)
	}
	data, err := channel.Exchange(ctx, i.server, i.seed[:], directory.EncodeRequest(rec))
	if errors.Is(err, channel.ErrUnavailable) {
		return nil, errNoListener
	}
	if err != nil {
		return nil, errSignaling
	}
	return signaling.ChannelReply(data)
}

func (i Invitation) register(ctx context.Context) (*channel.Host, error) {
	connect, done := context.WithTimeout(ctx, 20*time.Second)
	defer done()
	return channel.Open(connect, i.server, i.seed[:])
}

// A restarting creator must join the surviving mesh. When everyone was
// offline, the first returning member takes the vacant seat atomically.
// Give the existing mesh a head start on a concurrent failover.
func (s *Session) bootstrap() error {
	err := s.refresh(allowBootstrap)
	if !s.invite.provider.Public() || s.book != nil {
		return err
	}
	if errors.Is(err, errSignaling) && s.ctx.Err() == nil {
		err = s.refresh(allowBootstrap)
	}
	if !errors.Is(err, errNoListener) {
		return err
	}
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	case <-time.After(1200 * time.Millisecond):
	}
	h, err := s.invite.register(s.ctx)
	if errors.Is(err, channel.ErrUnavailable) {
		return s.refresh(allowBootstrap)
	}
	if err != nil {
		return errSignaling
	}
	s.mu.Lock()
	s.book = directory.New(s.id, s.wake)
	s.pendingHost = h
	s.mu.Unlock()
	return s.refresh(allowBootstrap)
}

// RetryInvitation distinguishes a transient broker failure from an invalid
// token, a full room, an access error or a denied device permission.
func RetryInvitation(err error) bool {
	return errors.Is(err, errSignaling) || errors.Is(err, errNoListener)
}
