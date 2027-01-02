package direct

import (
	"context"
	"crypto/cipher"
	"sync"
	"sync/atomic"
	"time"

	"losute/internal/direct/directory"
	"losute/internal/network"
	"losute/pkg/route"
)

type peer struct {
	mesh                   directory.Link
	entry                  entryRole
	card                   directory.Record
	avatar                 []byte
	fullAt                 time.Time
	lastVersion, sentTable uint64
	slot                   byte
	order                  uint64
	absent                 bool
	networks               transports
	dirty                  uint64
	candidates             routePair
	selected, backup       forwardingPath
	broadcastSeen          replayWindow
	ingress                stormGuard
	pair                   cipher.AEAD
	advert                 announcement
	relaySeq               uint64
	seen                   replayWindow
	PeerView
	ctx      context.Context
	cancel   context.CancelFunc
	paths    map[string]*path
	parallel bool
	demand   route.ChannelDemand
	picker   route.Selector
	sbd      route.SharedBottleneck
	pacer    route.Pacer
	writable notice
	pending  *deviceQueue
	lastSend time.Time
	decodeMu sync.Mutex
	decoder  *route.Decoder
	acks     streamProgress
	seq      uint64
	last     string
}

type path struct {
	extras []*path // base channel owns consecutive siblings in negotiation order

	mtuEpoch      atomic.Uint64
	busy          atomic.Bool
	probeNet      *probeNet
	stopSetup     context.CancelFunc
	plan          *network.Plan
	endpoint      string
	local, remote offer
	changed       notice
	ice           ICEView
	sample        route.Sample
	updated       time.Time
	out, urgent   chan route.Packet
}
