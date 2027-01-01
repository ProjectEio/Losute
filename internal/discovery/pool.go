// Package discovery manages per-family STUN selection and measurements.
package discovery

import (
	"net/netip"
	"sync"
	"time"

	"github.com/pion/stun/v4"
)

const (
	maxActiveUDPSTUN = 6
	maxObserveSTUN   = 4
	stunProbeTarget  = 8
	stunProbeBatch   = 8
	stunProbeTimeout = 1200 * time.Millisecond
	stunRefreshEvery = 5 * time.Minute
	stunBaseBackoff  = 30 * time.Second
	stunMaxBackoff   = 10 * time.Minute
)

type udpSTUNEntry struct {
	uri          *stun.URI
	ip           netip.Addr
	rtt          time.Duration
	ok           bool
	failures     int
	backoffUntil time.Time
}

type tcpSTUNEntry struct {
	addr         string
	rtt          time.Duration
	ok           bool
	failures     int
	backoffUntil time.Time
}

type Pool struct {
	mu        sync.Mutex
	udp       []udpSTUNEntry
	tcp       []tcpSTUNEntry
	tcpIndex  map[string]int
	udpCursor int
	tcpCursor int
}

func New(urls []*stun.URI, tcpServers []string) *Pool {
	p := &Pool{
		udp:      make([]udpSTUNEntry, len(urls)),
		tcp:      make([]tcpSTUNEntry, len(tcpServers)),
		tcpIndex: make(map[string]int, len(tcpServers)),
	}
	for i, u := range urls {
		p.udp[i] = udpSTUNEntry{uri: u}
	}
	for i, addr := range tcpServers {
		p.tcp[i] = tcpSTUNEntry{addr: addr}
		p.tcpIndex[addr] = i
	}
	return p
}

func (p *Pool) UDPCount() int { return len(p.udp) }
func (p *Pool) TCPCount() int { return len(p.tcp) }
