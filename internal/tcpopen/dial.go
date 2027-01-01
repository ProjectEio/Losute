package tcpopen

import (
	"cmp"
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
	race.wg.Go(func() {
		if err := race.dialUntilClaimed(&d, network, peer.String(), local); err != nil {
			errCh <- err
		}
	})

	select {
	case c := <-race.winCh:
		return race.finish(c, nil)
	case err := <-errCh:
		return race.finish(nil, err)
	}
}

// A successful claim publishes to winCh. Only terminal errors go to errCh.
func (r *tcpRace) dialUntilClaimed(d *net.Dialer, network, target string, local netip.AddrPort) error {
	const maxBackoff = 400 * time.Millisecond
	backoff := 150 * time.Millisecond
	var lastErr error
	for r.ctx.Err() == nil {
		attempt, cancel := context.WithTimeout(r.ctx, 2*time.Second)
		conn, err := d.DialContext(attempt, network, target)
		cancel()
		switch {
		case err == nil:
			tc := conn.(*net.TCPConn)
			if addrPortOf(tc.LocalAddr()) != local {
				_ = tc.Close()
				return errors.New("TCP mapping changed")
			}
			lastErr = r.claim(tc)
			if lastErr == nil {
				return nil
			}
		case r.ctx.Err() != nil:
			return cmp.Or(lastErr, r.ctx.Err())
		case errors.Is(err, refused):
			lastErr = ErrRefused
		case dialTimedOut(err):
			lastErr = err
			if !sleepCtx(r.ctx, 100*time.Millisecond) {
				return lastErr
			}
			continue
		default:
			return err
		}
		if !sleepCtx(r.ctx, backoff) {
			return lastErr
		}
		backoff = min(backoff*3/2, maxBackoff)
	}
	return cmp.Or(lastErr, r.ctx.Err())
}

func dialTimedOut(err error) bool {
	nerr, ok := errors.AsType[net.Error](err)
	return errors.Is(err, context.DeadlineExceeded) || (ok && nerr.Timeout())
}

var ErrRefused = errors.New("peer refused TCP open")
