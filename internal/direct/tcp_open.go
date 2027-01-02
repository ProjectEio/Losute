package direct

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/tcpopen"
)

type tcpOpenResult struct {
	stream     *tcpStream
	rtt        time.Duration
	localType  string
	remoteType string
}

func (s *Session) tcpVerifier(p *peer, network string, gen, phase int, localUser, remoteUser string) (tcpopen.Verify, func(*net.TCPConn, string, string) tcpOpenResult) {
	tx := tcpProofAAD(network, gen, phase, s.id, p.ID, localUser, remoteUser)
	rx := tcpProofAAD(network, gen, phase, p.ID, s.id, remoteUser, localUser)
	var mu sync.Mutex
	authed := make(map[*net.TCPConn]tcpOpenResult)
	verify := func(ctx context.Context, tc *net.TCPConn) error {
		_ = tc.SetNoDelay(true)
		tuneSocketBuffers(tc)
		stream := &tcpStream{Conn: tc}
		rtt, err := stream.authenticate(ctx, p.pair, s.id < p.ID, tx, rx)
		if err != nil {
			return err
		}
		mu.Lock()
		authed[tc] = tcpOpenResult{stream: stream, rtt: rtt}
		mu.Unlock()
		return nil
	}
	take := func(tc *net.TCPConn, localType, remoteType string) tcpOpenResult {
		if tc == nil {
			return tcpOpenResult{}
		}
		mu.Lock()
		res := authed[tc]
		delete(authed, tc)
		mu.Unlock()
		res.localType, res.remoteType = localType, remoteType
		return res
	}
	return verify, take
}

func (s *Session) openTCP(p *peer, l *path, n ice.NetworkType, gen int, start time.Time) string {
	s.mu.Lock()
	local, remote := l.local, l.remote
	if s.obsolete(l, gen) || remote.Generation != gen || !local.Complete || !remote.Complete {
		s.mu.Unlock()
		return "restart"
	}
	l.ice.State = "tcp-opening"
	s.mu.Unlock()

	var res tcpOpenResult
	var failure string
	if n.IsIPv4() {
		res, failure = s.openTCP4(p, l, gen, local.User, remote.User)
	} else {
		res, failure = s.openTCP6(p, l, gen, local, remote)
	}
	if res.stream == nil {
		return failure
	}
	defer res.stream.Close()
	return s.activatePath(p, l, n, gen, start, res.stream, float64(res.rtt)/float64(time.Millisecond), res.localType, res.remoteType)
}

func (s *Session) openTCP6(p *peer, l *path, gen int, local, remote offer) (tcpOpenResult, string) {
	from, to := tcp6Endpoint(local), tcp6Endpoint(remote)
	if !from.IsValid() || !to.IsValid() || from == to {
		return tcpOpenResult{}, "tcp-no-peer"
	}
	verify, take := s.tcpVerifier(p, l.ice.Network, gen, 0, local.User, remote.User)
	_, setup, stop := s.startSetup(p, l, gen)
	ctx, cancel := context.WithTimeout(setup, 6*time.Second)
	c, err := tcpopen.Dial6(ctx, from, to, verify)
	cancel()
	stop()
	return take(c, "so", "so"), tcpFailure(err)
}

func tcpFailure(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, errTCPProof) {
		return "tcp-auth"
	}
	if errors.Is(err, tcpopen.ErrRefused) {
		return "tcp-refused"
	}
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		return "tcp-timeout"
	}
	return "tcp-failed"
}
