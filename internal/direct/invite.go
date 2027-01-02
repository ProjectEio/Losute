package direct

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

// Starting an invitation must not block existing ICE writers or membership updates.
func (s *Session) openDirectory(provider tunnel.Provider) error {
	if provider != tunnel.ProviderLocal && s.opts.LoopbackOnly {
		return errors.New("本机测试模式不开放公网邀请")
	}
	if provider.Public() {
		return s.openChannel()
	}
	if provider != tunnel.ProviderLocal {
		return errors.New("无效的邀请方式")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	url := fmt.Sprintf("http://127.0.0.1:%d", ln.Addr().(*net.TCPAddr).Port)
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopInvite != nil {
		s.stopInvite()
	}

	s.inviteError = ""
	s.inviteCtx, s.stopInvite = ctx, cancel
	s.invite.base, s.invite.provider = url, provider
	s.setEntry(entryRole{})
	s.publicSignal = ""
	listener := &http.Server{Handler: signaling.Endpoint{Book: s.book, Token: s.invite.token}, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second, MaxHeaderBytes: 8192}
	s.workers.Go(func() { defer cancel(); _ = listener.Serve(ln) })
	s.workers.Go(func() { <-ctx.Done(); _ = listener.Close() })
	return nil
}

// An invitation is a local service for new arrivals. Opening one never
// changes the control path, the room key, or another member's listener.
func (s *Session) Switch(provider tunnel.Provider) error {
	s.inviteMu.Lock()
	defer s.inviteMu.Unlock()
	if err := s.refresh(requireLocal); err != nil {
		return err
	}
	return s.openDirectory(provider)
}

// CloseInvite stops only this member's invitation listener and tunnel.
// Existing room membership, mesh links, and the room key stay intact so
// this member (or any other peer) can reopen an invitation later.
func (s *Session) CloseInvite() {
	s.inviteMu.Lock()
	defer s.inviteMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopInvite != nil {
		s.stopInvite()
		s.stopInvite, s.inviteCtx = nil, nil
		s.publicSignal, s.inviteError = "", ""
		s.setEntry(entryRole{})
	}
}
