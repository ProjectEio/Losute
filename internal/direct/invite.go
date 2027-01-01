package direct

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"losute/pkg/tunnel"
)

// Starting an invitation must not block existing ICE writers or membership updates.
func (s *Session) openDirectory(provider tunnel.Provider) error {
	if provider != tunnel.ProviderLocal && s.opts.LoopbackOnly {
		return errors.New("本机测试模式不开放公网邀请")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	timeout := time.AfterFunc(30*time.Second, cancel)
	url, wait, err := tunnel.Open(ctx, provider, ln.Addr().(*net.TCPAddr).Port, s.opts.DevAccount)
	if expired := !timeout.Stop(); err != nil || expired || ctx.Err() != nil {
		cancel()
		ln.Close()
		if wait != nil {
			_ = wait()
		}
		if err == nil || expired {
			err = errors.New("创建邀请已取消或超时")
		}
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.stopInvite != nil {
		s.stopInvite()
	}

	s.inviteError = ""
	s.inviteCtx, s.stopInvite = ctx, cancel
	s.invite.base, s.invite.provider = url, provider
	s.checkPublicSignal(ctx, url, provider)
	listener := &http.Server{Handler: s.book, ReadTimeout: 6 * time.Second, WriteTimeout: 6 * time.Second, MaxHeaderBytes: 8192}
	s.workers.Go(func() { defer cancel(); _ = listener.Serve(ln) })
	s.workers.Go(func() { <-ctx.Done(); _ = listener.Close() })
	if wait != nil {
		s.workers.Go(func() { defer cancel(); _ = wait() })
	}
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
		s.publicSignal = ""
	}
}
