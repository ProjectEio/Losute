package direct

import (
	"io"
	"time"

	"github.com/pion/ice/v4"
)

func (s *Session) activatePath(p *peer, l *path, n ice.NetworkType, gen int, start time.Time, conn io.ReadWriteCloser, rttMS float64, localType, remoteType string) string {
	s.mu.Lock()
	if p.ctx.Err() != nil || l.remote.Generation != gen || s.obsolete(l, gen) {
		s.mu.Unlock()
		return "restart"
	}
	l.ice.State = "connected"
	l.ice.LocalType, l.ice.RemoteType = localType, remoteType
	l.ice.SetupMS = time.Since(start).Milliseconds()
	if p.parallel && l.ice.Network == n.String() {
		s.ensureCompanion(p, n, l)
	}
	s.mu.Unlock()
	s.transport(p, l, conn, n.String(), gen, rttMS)
	return "restart"
}
