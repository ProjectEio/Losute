package tcpopen

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"time"
)

// RetryEndpoint tries a bounded set of local allocations against just the
// exchanged endpoint. Each worker gets one attempt. Authentication is
// mandatory, and the first verified connection cancels all other workers.
func RetryEndpoint(ctx context.Context, peer netip.AddrPort, verify Verify) (*net.TCPConn, error) {
	if !peer.Addr().Is4() || peer.Port() < 1024 || verify == nil {
		return nil, errors.New("invalid paired endpoint")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	const attempts = 12
	race := newTCPRace(ctx, verify)
	shield := openPunchShield(peer.Addr().Unmap(), 0)
	defer shield.Close()
	type failure struct {
		err      error
		rejected bool
	}
	results := make(chan failure, attempts)
	dial := func() {
		d := net.Dialer{Timeout: 1300 * time.Millisecond}
		c, err := d.DialContext(race.ctx, "tcp4", peer.String())
		if err != nil {
			if errors.Is(err, refused) {
				err = ErrRefused
			}
			results <- failure{err: err}
			return
		}
		if err = race.claim(c.(*net.TCPConn)); err != nil {
			// A dropped stream while reading the proof is still a
			// transport failure. A bad proof ends the round.
			var networkErr net.Error
			interrupted := errors.As(err, &networkErr) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
			results <- failure{err: err, rejected: !interrupted}
		}
	}

	// A failed proof is definitive for this endpoint. Only transport
	// failures warrant allocating another local socket.
	timer := time.NewTimer(0)
	defer timer.Stop()
	started, completed := 0, 0
	for {
		select {
		case <-ctx.Done():
			return race.finish(nil, ctx.Err())
		case conn := <-race.winCh:
			return race.finish(conn, nil)
		case <-timer.C:
			if race.ctx.Err() == nil {
				race.wg.Go(dial)
				started++
				if started < attempts {
					timer.Reset(180 * time.Millisecond)
				}
			}
		case f := <-results:
			completed++
			if ctx.Err() != nil {
				return race.finish(nil, ctx.Err())
			}
			if f.rejected || completed == attempts {
				return race.finish(nil, f.err)
			}
		}
	}
}
