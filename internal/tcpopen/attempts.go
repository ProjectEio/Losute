package tcpopen

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Scan implements the Cone/Scanner side of TCP birthday & sequential-prediction
// hole punching. It keeps a listener open on b.Local() while firing paced
// short-lived outbound SYNs from b.Local() to each target port on peerIP.
// Closing a SYN_SENT socket does not send RST, so every outbound SYN opens a
// NAT pinhole that the concurrent listener can immediately accept on.
func (b *Binding) Scan(ctx context.Context, peerIP netip.Addr, ports []uint16, verify Verify) (*net.TCPConn, error) {
	peerIP = peerIP.Unmap()
	if !peerIP.Is4() || len(ports) == 0 || peerIP == b.mapped.Addr() {
		return nil, errors.New("invalid TCP scan target")
	}
	local := b.Local()
	anchorRemote := addrPortOf(b.anchor.RemoteAddr())
	race := newTCPRace(ctx, verify)
	shield := openPunchShield(peerIP, local.Port())
	defer shield.Close()
	race.startListener("tcp4", local, peerIP, 32, true)

	if shield != nil {
		// Fast zero-socket raw low-TTL SYN sweep: punches all Cone pinholes
		// across local NATs in ~100ms while startListener passively accepts.
		race.wg.Add(1)
		go func() {
			defer race.wg.Done()
			for pass := range 2 {
				for i, port := range ports {
					if race.ctx.Err() != nil {
						return
					}
					if port < 1024 {
						continue
					}
					target := netip.AddrPortFrom(peerIP, port)
					if target == b.mapped || target == local || target == anchorRemote {
						continue
					}
					shield.InjectSYN(local, target, prePunchTTL)
					if (i+1)%8 == 0 && !sleepCtx(race.ctx, time.Millisecond) {
						return
					}
				}
				if pass == 0 && !sleepCtx(race.ctx, 900*time.Millisecond) {
					return
				}
			}
		}()
	}

	osPorts := ports
	if shield != nil && len(osPorts) > 64 {
		// WinDivert covers the full grid/birthday space; keep OS full-TTL dials
		// on the leading sequential window for Simultaneous Open compatibility.
		osPorts = osPorts[:64]
	}

	race.wg.Add(1)
	go func() {
		defer race.wg.Done()
		const (
			maxConcurrent = 64
			holdTimeout   = 220 * time.Millisecond
			paceEvery     = 4
			paceDelay     = 12 * time.Millisecond
		)
		sem := make(chan struct{}, maxConcurrent)
		d := net.Dialer{LocalAddr: b.anchor.LocalAddr(), Control: reuse}
		// Full pass followed by a quick re-probe of the leading sequential window.
		for _, pass := range [2][]uint16{osPorts, osPorts[:min(len(osPorts), 48)]} {
			for i, port := range pass {
				if port < 1024 {
					continue
				}
				target := netip.AddrPortFrom(peerIP, port)
				if target == b.mapped || target == local || target == anchorRemote {
					continue
				}
				select {
				case sem <- struct{}{}:
				case <-race.ctx.Done():
					return
				}
				race.wg.Add(1)
				go func(dst string) {
					defer race.wg.Done()
					defer func() { <-sem }()
					attemptCtx, acancel := context.WithTimeout(race.ctx, holdTimeout)
					conn, err := d.DialContext(attemptCtx, "tcp4", dst)
					acancel()
					if err != nil {
						return
					}
					tc := conn.(*net.TCPConn)
					if addrPortOf(tc.LocalAddr()) != local {
						_ = tc.Close()
						return
					}
					_ = race.claim(tc)
				}(target.String())
				if (i+1)%paceEvery == 0 && !sleepCtx(race.ctx, paceDelay) {
					return
				}
			}
		}
	}()

	select {
	case c := <-race.winCh:
		return race.finish(c, nil)
	case <-ctx.Done():
		return race.finish(nil, ctx.Err())
	}
}

// Spray implements the Symmetric/Sprayer side of TCP birthday hole punching.
// It opens up to count paced outbound TCP sockets from distinct ephemeral
// local ports targeting the peer's fixed Cone endpoint.
func Spray(ctx context.Context, peer netip.AddrPort, count int, verify Verify) (*net.TCPConn, error) {
	if !peer.Addr().Is4() || peer.Port() < 1024 {
		return nil, errors.New("invalid TCP spray peer")
	}
	count = min(max(count, 1), 256)
	race := newTCPRace(ctx, verify)
	shield := openPunchShield(peer.Addr().Unmap(), 0)
	defer shield.Close()
	target := peer.String()
	d := net.Dialer{}

	const (
		rampDelay      = 12 * time.Millisecond
		attemptTimeout = 1800 * time.Millisecond
		refusedDelay   = 260 * time.Millisecond
		timeoutDelay   = 120 * time.Millisecond
	)

	race.wg.Add(1)
	go func() {
		defer race.wg.Done()
		for i := range count {
			if race.ctx.Err() != nil {
				return
			}
			race.wg.Add(1)
			go func() {
				defer race.wg.Done()
				for race.ctx.Err() == nil {
					attemptCtx, acancel := context.WithTimeout(race.ctx, attemptTimeout)
					conn, err := d.DialContext(attemptCtx, "tcp4", target)
					acancel()
					if err == nil {
						if race.claim(conn.(*net.TCPConn)) == nil {
							return
						}
						if !sleepCtx(race.ctx, refusedDelay) {
							return
						}
						continue
					}
					if race.ctx.Err() != nil {
						return
					}
					wait := timeoutDelay
					if errors.Is(err, refused) {
						wait = refusedDelay
					}
					if !sleepCtx(race.ctx, wait) {
						return
					}
				}
			}()
			if i+1 < count && !sleepCtx(race.ctx, rampDelay) {
				return
			}
		}
	}()

	select {
	case c := <-race.winCh:
		return race.finish(c, nil)
	case <-ctx.Done():
		return race.finish(nil, ctx.Err())
	}
}

// DialSeq implements opposite-slope sequential-port TCP hole punching for
// Symmetric-Seq <-> Symmetric-Seq peers. Targets are dialed in strict order
// from fresh ephemeral sockets so the local NAT assigns sequential external
// ports matching the peer's crossing trajectory.
func DialSeq(ctx context.Context, targets []netip.AddrPort, verify Verify) (*net.TCPConn, error) {
	if len(targets) == 0 {
		return nil, errors.New("no TCP sequential targets")
	}
	race := newTCPRace(ctx, verify)
	shield := openPunchShield(targets[0].Addr().Unmap(), 0)
	defer shield.Close()
	const (
		maxConcurrent  = 64
		paceDelay      = 15 * time.Millisecond
		attemptTimeout = 2200 * time.Millisecond
	)
	sem := make(chan struct{}, maxConcurrent)
	d := net.Dialer{}

	race.wg.Add(1)
	go func() {
		defer race.wg.Done()
		for i, target := range targets {
			if !target.Addr().Is4() || target.Port() < 1024 {
				continue
			}
			select {
			case sem <- struct{}{}:
			case <-race.ctx.Done():
				return
			}
			race.wg.Add(1)
			go func(dst string) {
				defer race.wg.Done()
				defer func() { <-sem }()
				attemptCtx, acancel := context.WithTimeout(race.ctx, attemptTimeout)
				conn, err := d.DialContext(attemptCtx, "tcp4", dst)
				acancel()
				if err == nil {
					_ = race.claim(conn.(*net.TCPConn))
				}
			}(target.String())
			if i+1 < len(targets) && !sleepCtx(race.ctx, paceDelay) {
				return
			}
		}
	}()

	allDone := make(chan struct{})
	go func() {
		race.wg.Wait()
		close(allDone)
	}()

	select {
	case c := <-race.winCh:
		return race.finish(c, nil)
	case <-allDone:
		return race.finish(nil, context.DeadlineExceeded)
	case <-ctx.Done():
		return race.finish(nil, ctx.Err())
	}
}
