package direct

import (
	"net"
	"slices"

	"github.com/pion/ice/v4"
)

func (s *Session) allowed(c ice.Candidate, n ice.NetworkType) bool {
	if c.NetworkType() != n || c.Component() != 1 || c.Port() < 1024 || c.Port() > 65535 {
		return false
	}
	if n.IsTCP() && c.TCPType() != ice.TCPTypePassive {
		return false // Pion creates the corresponding active side on demand.
	}
	if c.Type() != ice.CandidateTypeHost && !(n.IsUDP() && c.Type() == ice.CandidateTypeServerReflexive) {
		return false
	}
	ip := net.ParseIP(c.Address())
	if v4 := ip.To4(); s.opts.Access != "" && v4 != nil && v4[0] == 10 && v4[1] == 0 && v4[2] == s.lan.prefix[2] {
		return false
	}
	if s.opts.LoopbackOnly {
		return ip.IsLoopback()
	}
	return ip.IsGlobalUnicast()
}

// Remote snapshots have been checked by offer.advances. Only submit
// their new suffix to the current agent, including during ICE checks.
type remoteFeed struct {
	read     int
	accepted []ice.Candidate
}

func (f *remoteFeed) apply(s *Session, n ice.NetworkType, o offer, add func(ice.Candidate) error) {
	for _, raw := range o.Candidates[f.read:] {
		f.read++
		c, err := ice.UnmarshalCandidate(raw)
		if err != nil || !s.allowed(c, n) || slices.ContainsFunc(f.accepted, c.Equal) {
			continue
		}
		if add(c) == nil {
			f.accepted = append(f.accepted, c)
		}
	}
}
