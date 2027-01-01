package direct

import (
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"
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
		_ = h.Serve(func(req []byte) []byte {
			status, body := book.respond(req)
			return append(binary.BigEndian.AppendUint16(nil, uint16(status)), body...)
		})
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

func (h *hub) respond(raw []byte) (int, []byte) {
	in, ok := decodeSignalRequest(raw)
	if !ok || in.ID == h.self || !in.valid() {
		return http.StatusBadRequest, nil
	}
	records := h.update(in)
	if records != nil && len(records) == 0 && in.Cursor != 0 {
		return http.StatusGone, nil
	}
	if records == nil {
		return http.StatusConflict, nil
	}
	return http.StatusOK, encodeSignalResponse(records)
}
func (i Invitation) remote(ctx context.Context, rec record) (map[string]record, error) {
	data, err := channel.Exchange(ctx, i.server, i.seed[:], encodeSignalRequest(rec))
	if errors.Is(err, channel.ErrUnavailable) {
		return nil, errors.New("邀请已关闭或过期，可用原令牌重建房间")
	}
	if err != nil || len(data) < 2 {
		return nil, errors.New("无法连接信令服务器")
	}
	switch binary.BigEndian.Uint16(data) {
	case http.StatusGone:
		return nil, errExpired
	case http.StatusConflict:
		return nil, errors.New("房间已满")
	case http.StatusOK:
		if len(data) <= maxSignalResponse+2 {
			if items, ok := decodeSignalResponse(data[2:]); ok {
				return items, nil
			}
		}
	}
	return nil, errors.New("无效的邀请响应")
}
