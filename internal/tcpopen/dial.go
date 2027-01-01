package tcpopen

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Dial actively opens a connection to the single endpoint exchanged with
// the other member, while running a short-lived hybrid listener on b.Local().
func (b *Binding) Dial(ctx context.Context, peer netip.AddrPort, verify Verify) (*net.TCPConn, error) {
	if !peer.Addr().Is4() || peer.Port() < 1024 || peer == b.mapped || peer == b.Local() || peer == addrPortOf(b.anchor.RemoteAddr()) {
		return nil, errors.New("invalid peer endpoint")
	}
	return dial(ctx, net.Dialer{LocalAddr: b.anchor.LocalAddr(), Control: reuse}, "tcp4", peer, verify)
}

// Dial6 reuses the port of the now-closed passive ICE candidate. IPv6
// needs no STUN allocation, but still uses socket reuse for hybrid open.
func Dial6(ctx context.Context, local, peer netip.AddrPort, verify Verify) (*net.TCPConn, error) {
	if !local.Addr().Is6() || !peer.Addr().Is6() || local.Port() < 1024 || peer.Port() < 1024 || peer == local {
		return nil, errors.New("invalid IPv6 endpoints")
	}
	return dial(ctx, net.Dialer{LocalAddr: net.TCPAddrFromAddrPort(local), Control: reuse}, "tcp6", peer, verify)
}

// Run a hybrid simultaneous open: keep a short-lived listener on the exact
// local endpoint while retrying outbound connects across the dial window.
func dial(ctx context.Context, d net.Dialer, network string, peer netip.AddrPort, verify Verify) (*net.TCPConn, error) {
	local := addrPortOf(d.LocalAddr)
	if !local.IsValid() {
		return nil, errors.New("invalid local TCP endpoint")
	}
	race := newTCPRace(ctx, verify)
	shield := openPunchShield(peer.Addr().Unmap(), local.Port())
	defer shield.Close()
	race.startListener(network, local, peer.Addr().Unmap(), 8, false)
	if shield != nil {
		// Pre-heat local NAT/CGNAT pinholes with low-TTL SYNs that expire in
		// the ISP backbone before reaching the peer's NAT.
		shield.InjectSYN(local, peer, prePunchTTL)
		if sleepCtx(race.ctx, 15*time.Millisecond) {
			shield.InjectSYN(local, peer, prePunchTTL)
		}
	}

	errCh := make(chan error, 1)
	race.wg.Add(1)
	go func() {
		defer race.wg.Done()
		const (
			attemptTimeout = 2 * time.Second
			initialBackoff = 150 * time.Millisecond
			maxBackoff     = 400 * time.Millisecond
		)
		backoff := initialBackoff
		var lastErr error
		for race.ctx.Err() == nil {
			attemptCtx, acancel := context.WithTimeout(race.ctx, attemptTimeout)
			conn, err := d.DialContext(attemptCtx, network, peer.String())
			acancel()
			if err == nil {
				tc := conn.(*net.TCPConn)
				if addrPortOf(tc.LocalAddr()) != local {
					_ = tc.Close()
					errCh <- errors.New("TCP mapping changed")
					return
				}
				if verr := race.claim(tc); verr != nil {
					lastErr = verr
					if !sleepCtx(race.ctx, backoff) {
						break
					}
					backoff = min(backoff*3/2, maxBackoff)
					continue
				}
				return
			}
			if race.ctx.Err() != nil {
				break
			}
			if errors.Is(err, refused) {
				lastErr = ErrRefused
				if !sleepCtx(race.ctx, backoff) {
					break
				}
				backoff = min(backoff*3/2, maxBackoff)
				continue
			}
			var nerr net.Error
			if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &nerr) && nerr.Timeout()) {
				lastErr = err
				if !sleepCtx(race.ctx, 100*time.Millisecond) {
					break
				}
				continue
			}
			errCh <- err
			return
		}
		if lastErr != nil {
			errCh <- lastErr
			return
		}
		errCh <- race.ctx.Err()
	}()

	select {
	case c := <-race.winCh:
		return race.finish(c, nil)
	case err := <-errCh:
		return race.finish(nil, err)
	}
}

var ErrRefused = errors.New("peer refused TCP open")
