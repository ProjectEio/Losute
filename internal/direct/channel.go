package direct

import (
	"context"
	"errors"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"

	"losute/internal/direct/directory"
	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

// The invitation lease affects only discovery. Established peers keep their local book.
func (s *Session) openChannel() error {
	s.mu.Lock()
	inv, book := s.invite, s.book
	s.mu.Unlock()
	if !inv.server.Valid() || book == nil {
		return errors.New("缺少受信任的信令服务器")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	connect, done := context.WithTimeout(ctx, 20*time.Second)
	h, err := channel.Open(connect, inv.server, inv.seed[:])
	done()
	if err != nil {
		cancel()
		if errors.Is(err, channel.ErrUnavailable) {
			return errors.New("该房间已有邀请通道，请直接加入或等待过期")
		}
		return errors.New("无法连接信令服务器，请稍后再试")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopInvite != nil {
		s.stopInvite()
	}
	s.inviteCtx, s.stopInvite = ctx, cancel
	s.invite.provider = tunnel.ProviderServer
	s.inviteExpires = time.Now().Add(h.Lifetime)
	s.publicSignal, s.inviteError = "ready", ""
	expires := s.inviteExpires
	s.workers.Go(func() {
		stop := context.AfterFunc(ctx, h.Close)
		timer := time.AfterFunc(h.Lifetime, h.Close)
		_ = h.Serve(signaling.ChannelHandler(book))
		timer.Stop()
		stop()
		s.mu.Lock()
		if s.inviteCtx == ctx && ctx.Err() == nil {
			s.publicSignal = ""
			if time.Now().Add(2 * time.Second).Before(expires) {
				s.inviteError = "邀请通道已断开，可重新开启"
			} else {
				s.inviteError = "邀请已过期，可用原令牌重新开启"
			}
		}
		s.mu.Unlock()
		cancel()
	})
	return nil
}

func (i Invitation) exchange(ctx context.Context, rec directory.Record) (map[string]directory.Record, error) {
	if !i.provider.Public() {
		return signaling.ExchangeLocal(ctx, i.base, i.provider, i.token, rec)
	}
	data, err := channel.Exchange(ctx, i.server, i.seed[:], directory.EncodeRequest(rec))
	if errors.Is(err, channel.ErrUnavailable) {
		return nil, errors.New("邀请已关闭或过期，可用原令牌重建房间")
	}
	if err != nil {
		return nil, errors.New("无法连接信令服务器")
	}
	return signaling.ChannelReply(data)
}
