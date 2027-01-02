// Package direct implements a peer-to-peer network with member forwarding.
// The signaling endpoint stores encrypted profiles and addressed ICE descriptions.
package direct

import (
	"crypto/cipher"
	"slices"

	"losute/internal/direct/directory"
	"losute/internal/traversal"
	"losute/pkg/route"
)

const (
	maxPathEntries = route.MaxPaths
)

func sealBinary(key cipher.AEAD, aad string, raw []byte) []byte {
	return key.Seal(nil, nil, raw, []byte(aad))
}

func openBinary(key cipher.AEAD, aad string, raw []byte) ([]byte, bool) {
	if key == nil || len(raw) > directory.MaxLetter {
		return nil, false
	}
	data, err := key.Open(nil, nil, raw, []byte(aad))
	return data, err == nil
}

type offer struct {
	Generation        int
	User, Password    string
	Candidates        []string
	Complete, OpenTCP bool
	Punch             traversal.Offer
}

const (
	maxCandidates     = 64
	maxCandidateBytes = 1024
)

// Candidate lists are immutable prefixes once published. Budget for all
// channels before publishing the first one, including the envelope tag,
// varints, generation, flags and an optional late punch descriptor.
func (o *offer) addCandidate(name, raw string) bool {
	if len(raw) > maxCandidateBytes || len(o.Candidates) >= maxCandidates || slices.Contains(o.Candidates, raw) {
		return false
	}
	const entryBudget = (directory.MaxLetter - 16 - 1) / maxPathEntries
	const fixed = 1 + 10 + 1 + 2 + 2 + 1 + 9
	size := fixed + len(name) + len(o.User) + len(o.Password) + 2 + len(raw)
	for _, c := range o.Candidates {
		size += 2 + len(c)
	}
	if size > entryBudget {
		return false
	}
	o.Candidates = append(o.Candidates, raw)
	return true
}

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
	Entry     entryRole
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
