package tcpopen

import (
	"context"
	"net"
	"net/netip"
	"sync"
	"time"
)

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// tcpRace coordinates concurrent dial/accept attempts, closing every losing
// socket and waiting for all goroutines to exit before returning the winner.
type tcpRace struct {
	ctx    context.Context
	cancel context.CancelFunc
	winCh  chan *net.TCPConn
	wg     sync.WaitGroup
	verify Verify
}

func newTCPRace(parent context.Context, verify Verify) *tcpRace {
	ctx, cancel := context.WithCancel(parent)
	return &tcpRace{ctx: ctx, cancel: cancel, winCh: make(chan *net.TCPConn, 1), verify: verify}
}

func (r *tcpRace) claim(tc *net.TCPConn) error {
	if r.verify != nil {
		if err := r.verify(r.ctx, tc); err != nil {
			_ = tc.Close()
			return err
		}
	}
	select {
	case r.winCh <- tc:
		r.cancel()
	default:
		_ = tc.Close()
	}
	return nil
}

func (r *tcpRace) finish(chosen *net.TCPConn, fallbackErr error) (*net.TCPConn, error) {
	r.cancel()
	r.wg.Wait()
	select {
	case extra := <-r.winCh:
		if chosen == nil {
			chosen = extra
		} else {
			_ = extra.Close()
		}
	default:
	}
	if chosen != nil {
		return chosen, nil
	}
	return nil, fallbackErr
}

func (r *tcpRace) startListener(network string, local netip.AddrPort, peerIP netip.Addr, maxRejected int, async bool) {
	lc := net.ListenConfig{Control: reuse}
	ln, err := lc.Listen(r.ctx, network, local.String())
	if err != nil {
		return
	}
	stopListen := context.AfterFunc(r.ctx, func() { _ = ln.Close() })
	var verifySem chan struct{}
	if async {
		verifySem = make(chan struct{}, 8)
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		defer stopListen()
		defer ln.Close()
		rejected := 0
		for {
			c, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			tc := c.(*net.TCPConn)
			remote := addrPortOf(tc.RemoteAddr())
			if !remote.IsValid() || remote.Addr() != peerIP || remote.Port() < 1024 {
				_ = tc.Close()
				rejected++
				if rejected >= maxRejected {
					return
				}
				continue
			}
			if async {
				select {
				case verifySem <- struct{}{}:
					r.wg.Add(1)
					go func(conn *net.TCPConn) {
						defer r.wg.Done()
						defer func() { <-verifySem }()
						_ = r.claim(conn)
					}(tc)
				case <-r.ctx.Done():
					_ = tc.Close()
					return
				}
				continue
			}
			if r.claim(tc) == nil {
				return
			}
			rejected++
			if rejected >= maxRejected {
				return
			}
		}
	}()
}
