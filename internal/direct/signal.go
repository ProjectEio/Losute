// Package direct implements a peer-to-peer network with member forwarding.
// The signaling endpoint stores encrypted profiles and addressed ICE descriptions.
package direct

import (
	"slices"
	"time"

	"losute/internal/traversal"
)

const (
	lease         = 15 * time.Second
	signalVersion = "3"
	invitePath    = "/v" + signalVersion + "/ice"
)

type offer struct {
	Generation        int
	User, Password    string
	Candidates        []string
	Complete, OpenTCP bool
	Punch             traversal.Offer
}

const maxCandidates = 64

// A poll may skip snapshots. Each one carries a cumulative, immutable
// prefix, so missing an intermediate response cannot lose a candidate.
func (o offer) advances(prev offer) bool {
	if o.Generation < 1 || o.Generation < prev.Generation || len(o.Candidates) > maxCandidates ||
		len(o.User) < 4 || len(o.User) > 256 || len(o.Password) < 22 || len(o.Password) > 256 ||
		(o.Punch != (traversal.Offer{}) && !o.Punch.Valid()) {
		return false
	}
	if o.Generation > prev.Generation {
		return true
	}
	n := len(prev.Candidates)
	if o.User != prev.User || o.Password != prev.Password || o.OpenTCP != prev.OpenTCP ||
		len(o.Candidates) < n || !slices.Equal(o.Candidates[:n], prev.Candidates) {
		return false
	}
	if !prev.Complete {
		if prev.Punch.Valid() && o.Punch != prev.Punch {
			return false
		}
		return o.Complete || len(o.Candidates) > n || (!prev.Punch.Valid() && o.Punch.Valid())
	}
	return o.Complete && len(o.Candidates) == n && !prev.Punch.Valid() && o.Punch.Valid()
}

type hello struct {
	Name, MAC string
	Networks  transports
	RelayKey  []byte
}

// A level-triggered wakeup. Multiple events coalesce, the actual state
// is always read from the latest snapshot under the owning lock.
type notice chan struct{}

func (n notice) send() {
	select {
	case n <- struct{}{}:
	default:
	}
}
