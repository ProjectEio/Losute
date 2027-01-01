package direct

import (
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"
	"losute/pkg/stun"
)

type multiNATKind int

const (
	multiOpen multiNATKind = iota
	multiFullCone
	multiPortRestricted
	multiSymRandom
)

type multiPacket struct {
	data []byte
	from *net.UDPAddr
}

type multiWorld struct {
	mu      sync.RWMutex
	routers map[netip.Addr]*multiRouter
	// The optional fault model is confined to this in-memory network.
	delay  func(src, dst netip.Addr) time.Duration
	closed atomic.Bool
}

func newMultiWorld() *multiWorld {
	return &multiWorld{routers: make(map[netip.Addr]*multiRouter)}
}

func (w *multiWorld) close() {
	w.closed.Store(true)
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, r := range w.routers {
		r.closeAll()
	}
}

func (w *multiWorld) addRouter(pubIP, localIP string, kind multiNATKind, seed uint64) *multiRouter {
	r := &multiRouter{
		world:       w,
		pubIP:       netip.MustParseAddr(pubIP),
		localIP:     netip.MustParseAddr(localIP),
		kind:        kind,
		rng:         rand.New(rand.NewPCG(seed, seed^0xa5a5a5a5a5a5a5a5)),
		nextLocal:   40000,
		socks:       make(map[uint16]*multiSock),
		coneByLocal: make(map[uint16]uint16),
		coneByPub:   make(map[uint16]uint16),
		coneAllowed: make(map[uint16]map[netip.AddrPort]bool),
		symByTuple:  make(map[symTuple]uint16),
		symByPub:    make(map[uint16]symTuple),
	}
	w.mu.Lock()
	w.routers[r.pubIP] = r
	w.mu.Unlock()
	return r
}

type symTuple struct {
	localPort uint16
	remote    netip.AddrPort
}

type multiRouter struct {
	world       *multiWorld
	pubIP       netip.Addr
	localIP     netip.Addr
	kind        multiNATKind
	mu          sync.Mutex
	rng         *rand.Rand
	nextLocal   uint16
	socks       map[uint16]*multiSock
	coneByLocal map[uint16]uint16
	coneByPub   map[uint16]uint16
	coneAllowed map[uint16]map[netip.AddrPort]bool
	symByTuple  map[symTuple]uint16
	symByPub    map[uint16]symTuple
}

func (r *multiRouter) closeAll() {
	r.mu.Lock()
	socks := make([]*multiSock, 0, len(r.socks))
	for _, s := range r.socks {
		socks = append(socks, s)
	}
	r.mu.Unlock()
	for _, s := range socks {
		_ = s.Close()
	}
}

func (r *multiRouter) allocRandPubLocked() uint16 {
	for range 200 {
		p := uint16(10000 + r.rng.IntN(50000))
		if _, usedC := r.coneByPub[p]; usedC {
			continue
		}
		if _, usedS := r.symByPub[p]; usedS {
			continue
		}
		return p
	}
	return 0
}

func (r *multiRouter) listen(port int) *multiSock {
	r.mu.Lock()
	defer r.mu.Unlock()
	var lp uint16
	if port > 0 {
		lp = uint16(port)
	} else {
		for {
			lp = r.nextLocal
			r.nextLocal++
			if r.nextLocal < 20000 {
				r.nextLocal = 20000
			}
			if _, exists := r.socks[lp]; !exists {
				break
			}
		}
	}
	s := &multiSock{
		router:    r,
		localPort: lp,
		localAddr: &net.UDPAddr{IP: net.IP(r.localIP.AsSlice()), Port: int(lp)},
		inbox:     make(chan multiPacket, 512),
		closeCh:   make(chan struct{}),
		changed:   make(chan struct{}),
	}
	r.socks[lp] = s
	return s
}

func (r *multiRouter) send(localPort uint16, payload []byte, dst *net.UDPAddr) {
	if r.world.closed.Load() || dst == nil || dst.Port <= 0 || dst.Port > 65535 {
		return
	}
	dstIP, ok := netip.AddrFromSlice(dst.IP.To4())
	if !ok {
		return
	}
	dstAP := netip.AddrPortFrom(dstIP, uint16(dst.Port))

	r.mu.Lock()
	var pubPort uint16
	switch r.kind {
	case multiOpen:
		pubPort = localPort
	case multiFullCone, multiPortRestricted:
		p, exists := r.coneByLocal[localPort]
		if !exists {
			p = r.allocRandPubLocked()
			if p == 0 {
				r.mu.Unlock()
				return
			}
			r.coneByLocal[localPort] = p
			r.coneByPub[p] = localPort
		}
		pubPort = p
		if r.kind == multiPortRestricted {
			if r.coneAllowed[localPort] == nil {
				r.coneAllowed[localPort] = make(map[netip.AddrPort]bool)
			}
			r.coneAllowed[localPort][dstAP] = true
		}
	case multiSymRandom:
		key := symTuple{localPort: localPort, remote: dstAP}
		p, exists := r.symByTuple[key]
		if !exists {
			p = r.allocRandPubLocked()
			if p == 0 {
				r.mu.Unlock()
				return
			}
			r.symByTuple[key] = p
			r.symByPub[p] = key
		}
		pubPort = p
	}
	r.mu.Unlock()

	r.world.mu.RLock()
	dstRouter := r.world.routers[dstIP]
	impair := r.world.delay
	r.world.mu.RUnlock()
	if dstRouter == nil {
		return
	}
	delay := 2 * time.Millisecond
	if impair != nil {
		delay = impair(r.pubIP, dstIP)
		if delay < 0 {
			return
		}
	}
	srcAP := netip.AddrPortFrom(r.pubIP, pubPort)
	data := append([]byte(nil), payload...)
	time.AfterFunc(delay, func() {
		if r.world.closed.Load() {
			return
		}
		dstRouter.deliver(srcAP, uint16(dst.Port), data)
	})
}

func (r *multiRouter) deliver(src netip.AddrPort, dstPort uint16, data []byte) {
	r.mu.Lock()
	var sock *multiSock
	switch r.kind {
	case multiOpen:
		sock = r.socks[dstPort]
	case multiFullCone:
		if lp, ok := r.coneByPub[dstPort]; ok {
			sock = r.socks[lp]
		}
	case multiPortRestricted:
		if lp, ok := r.coneByPub[dstPort]; ok && r.coneAllowed[lp][src] {
			sock = r.socks[lp]
		}
	case multiSymRandom:
		if key, ok := r.symByPub[dstPort]; ok && key.remote == src {
			sock = r.socks[key.localPort]
		}
	}
	r.mu.Unlock()
	if sock == nil || sock.closed.Load() {
		return
	}
	select {
	case sock.inbox <- multiPacket{data: data, from: net.UDPAddrFromAddrPort(src)}:
	default:
	}
}

type multiNetAdapter struct {
	transport.Net
	router *multiRouter
}

func (a *multiNetAdapter) Interfaces() ([]*transport.Interface, error) {
	nic := transport.NewInterface(net.Interface{Index: 1, Name: "eth0", Flags: net.FlagUp, MTU: 1500})
	nic.AddAddress(&net.IPNet{IP: net.IP(a.router.localIP.AsSlice()), Mask: net.CIDRMask(24, 32)})
	return []*transport.Interface{nic}, nil
}

func (a *multiNetAdapter) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	port := 0
	if addr != nil {
		port = addr.Port
	}
	return a.router.listen(port), nil
}

func newMultiTestEnv(t *testing.T, kinds ...multiNATKind) []Options {
	t.Helper()
	w := newMultiWorld()
	t.Cleanup(w.close)
	var urls []string
	for idx, ip := range []string{"192.0.2.11", "192.0.2.12"} {
		r := w.addRouter(ip, ip, multiOpen, uint64(idx+1))
		sock := r.listen(3478)
		go stun.ServeSTUN(sock, nil)
		urls = append(urls, "stun:"+ip+":3478")
	}
	var opts []Options
	for i, kind := range kinds {
		v, err := vnet.NewNet(&vnet.NetConfig{})
		if err != nil {
			t.Fatal(err)
		}
		r := w.addRouter(fmt.Sprintf("198.51.100.%d", i+10), fmt.Sprintf("10.%d.0.2", i+1), kind, uint64(100+i))
		opts = append(opts, Options{
			Name:           fmt.Sprint(i + 1),
			iceNet:         &multiNetAdapter{Net: v, router: r},
			STUN:           urls,
			STUNInterfaces: true,
			Networks:       []ice.NetworkType{ice.NetworkTypeUDP4},
		})
	}
	return opts
}
