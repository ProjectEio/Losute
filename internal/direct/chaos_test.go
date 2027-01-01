package direct

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// The STUN services and all UDP sockets here live in multiWorld. Only the
// invitation uses a real socket, on loopback. Keep the directional traces
// independent so that a busy neighbor cannot consume another link's outages.
type roomWeather struct {
	phase   atomic.Uint32
	traces  [50][50]atomic.Uint32
	dropped atomic.Uint64
}

func (w *roomWeather) delay(src, dst netip.Addr) time.Duration {
	phase := w.phase.Load()
	if phase == 0 || src.As4()[0] == 192 || dst.As4()[0] == 192 {
		return 2 * time.Millisecond
	}
	a, b := src.As4()[3]-10, dst.As4()[3]-10
	if phase == 2 && (a == 0 || b == 0) {
		w.dropped.Add(1)
		return -1
	}
	n := w.traces[a][b].Add(1)
	// Burst losses followed by a heavy tail, with asymmetric base delays.
	x := (n + uint32(a)*101 + uint32(b)*211) * 2654435761
	x ^= x >> 16
	x *= 2246822519
	if (n+uint32(a)*7+uint32(b))%103 < 3 || x%47 == 0 {
		w.dropped.Add(1)
		return -1
	}
	ms := 3 + (x>>8)%56
	if a < b {
		ms += 18
	}
	if x%11 == 0 {
		ms += 160 + (x>>16)%280
	}
	return time.Duration(ms) * time.Millisecond
}

type roomArrival struct {
	to  int
	at  time.Time
	raw []byte
}

type roomTrace struct {
	nodes []testNode
	in    chan roomArrival
	sent  []roomArrival
	seen  []bool
}

func (r *roomTrace) add(t *testing.T, node testNode) {
	index := len(r.nodes)
	r.nodes = append(r.nodes, node)
	ctx := t.Context()
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case pkt := <-node.device.rx:
				select {
				case r.in <- roomArrival{index, time.Now(), pkt}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
}

// Embed a unique ID in every UDP datagram. Check the whole IPv4 packet,
// including the destination and checksums, even if it arrived a phase late.
func (r *roomTrace) send(i int) {
	j := (i + 1) % len(r.nodes)
	n := len(r.sent)
	size := [...]int{64, 256, 850, maxUDP}[n%4]
	b := bytes.Repeat([]byte{byte(i)}, size)
	binary.BigEndian.PutUint32(b, uint32(n))
	packet := r.nodes[i].datagram(r.nodes[j], false, b)
	r.sent = append(r.sent, roomArrival{j, time.Now(), packet})
	r.seen = append(r.seen, false)
	r.nodes[i].device.tx <- packet
}

func (r *roomTrace) accept(t *testing.T, got roomArrival) (int, time.Duration) {
	t.Helper()
	if len(got.raw) < 32 {
		t.Fatal("truncated IPv4 datagram")
	}
	id := int(binary.BigEndian.Uint32(got.raw[28:]))
	if id >= len(r.sent) || r.sent[id].to != got.to || !bytes.Equal(r.sent[id].raw, got.raw) {
		t.Fatalf("wrong destination or payload, packet %d at member %d", id, got.to)
	}
	if r.seen[id] {
		t.Fatalf("duplicate packet %d", id)
	}
	r.seen[id] = true
	return id, got.at.Sub(r.sent[id].at)
}

// Every member must see the same roster and be able to reach its successor.
func (r *roomTrace) ready(t *testing.T) int {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		links, missing := 0, 0
		for i, node := range r.nodes {
			next := r.nodes[(i+1)%len(r.nodes)]
			node.mu.Lock()
			p := node.peers[next.id]
			if node.book == nil || len(node.peers) != len(r.nodes)-1 || p == nil || (p.Plan.Primary == "" && p.ViaID == "") {
				missing++
			}
			for _, peer := range node.peers {
				if peer.Plan.Primary != "" {
					links++
				}
			}
			node.mu.Unlock()
		}
		if missing == 0 {
			return links
		}
		if time.Now().After(deadline) {
			t.Fatalf("members=%d, missing roster or route on %d nodes, direct=%d", len(r.nodes), missing, links)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Measure time to first successful delivery per member after a join or
// partition. Retries use new IDs and never count towards the stress sample.
func (r *roomTrace) converge(t *testing.T) time.Duration {
	t.Helper()
	start := time.Now()
	base := len(r.sent)
	missing := len(r.nodes)
	got := make([]bool, missing)
	retry := time.NewTicker(150 * time.Millisecond)
	defer retry.Stop()
	sendMissing := func() {
		for i := range r.nodes {
			if !got[(i+1)%len(r.nodes)] {
				r.send(i)
			}
		}
	}
	sendMissing()
	for missing > 0 {
		select {
		case pkt := <-r.in:
			if n, _ := r.accept(t, pkt); n >= base && !got[pkt.to] {
				got[pkt.to] = true
				missing--
			}
		case <-retry.C:
			if time.Since(start) > 12*time.Second {
				t.Fatalf("members=%d missing deliveries to %v", len(got), got)
			}
			sendMissing()
		}
	}
	return time.Since(start)
}

// Separate adapter drops and relay admission failures from the network's
// injected faults. Include both sent and received traffic at each adapter.
func (r *roomTrace) drops() (adapter, forward uint64) {
	for _, node := range r.nodes {
		node.mu.Lock()
		adapter += node.lan.view.AdapterDrops
		forward += uint64(node.forwardDrops)
		node.mu.Unlock()
	}
	return
}

func (r *roomTrace) stress(t *testing.T, w *roomWeather, phase uint32) {
	t.Helper()
	const rounds = 40
	base := len(r.sent)
	adapter, forward := r.drops()
	dropped := w.dropped.Load()
	w.phase.Store(phase)
	start := time.Now()
	next := time.NewTicker(25 * time.Millisecond)
	defer next.Stop()
	round, unordered := 0, 0
	var last [50]int
	times := make([]time.Duration, 0, rounds*len(r.nodes))
	for {
		select {
		case pkt := <-r.in:
			id, d := r.accept(t, pkt)
			if id < base {
				continue
			}
			if id < last[pkt.to] {
				unordered++
			}
			last[pkt.to] = max(last[pkt.to], id)
			times = append(times, d)
		case <-next.C:
			if round < rounds {
				for i := range r.nodes {
					r.send(i)
				}
				round++
				continue
			}
			if time.Since(r.sent[len(r.sent)-1].at) < 700*time.Millisecond {
				continue
			}
			w.phase.Store(0)
			if len(times) == 0 {
				t.Fatalf("no data delivered during phase %d", phase)
			}
			slices.Sort(times)
			elapsed := time.Since(start)
			endAdapter, endForward := r.drops()
			recovered := r.converge(t)
			t.Logf("stress members=%d phase=%d sent=%d delivered=%d reordered=%d link_drops=%d p50=%v p95=%v elapsed=%v restored=%v adapter_drops=%d forward_drops=%d", len(r.nodes), phase, len(r.nodes)*rounds, len(times), unordered, w.dropped.Load()-dropped, times[len(times)/2], times[(len(times)*95-1)/100], elapsed, recovered, endAdapter-adapter, endForward-forward)
			return
		}
	}
}

// LOSUTE_CHAOS_SIZE=50 exercises each integer size from 2 through 50.
// A single growing room preserves the existing flows across each admission.
func TestGrowingRoomMixedNAT(t *testing.T) {
	raw := os.Getenv("LOSUTE_CHAOS_SIZE")
	if raw == "" {
		t.Skip("set LOSUTE_CHAOS_SIZE between 2 and 50")
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 2 || n > 50 {
		t.Fatal("expected 2 to 50 members")
	}
	kinds := make([]multiNATKind, n)
	for i := range kinds {
		kinds[i] = [...]multiNATKind{multiFullCone, multiPortRestricted, multiFullCone, multiSymRandom, multiFullCone, multiFullCone}[i%6]
	}
	opts := newMultiTestEnv(t, kinds...)
	world := opts[0].iceNet.(*multiNetAdapter).router.world
	w := new(roomWeather)
	world.mu.Lock()
	world.delay = w.delay
	world.mu.Unlock()
	r := roomTrace{in: make(chan roomArrival, 4096)}
	var code string
	for i, opt := range opts {
		start := time.Now()
		node := startWithOptions(t, code, opt)
		r.add(t, node)
		if i == 0 {
			code = node.Status().Code
			continue
		}
		links := r.ready(t)
		setup := time.Since(start)
		first := r.converge(t)
		m := i + 1
		t.Logf("join members=%d ready=%v ring=%v direct=%d possible=%d", m, setup, first, links, m*(m-1))
		if m == 2 || m == 6 || m == 12 || m == 25 || m == 37 || m == n {
			t.Run(fmt.Sprintf("load-%d", m), func(t *testing.T) {
				r.stress(t, w, 1)
				if m >= 6 {
					r.stress(t, w, 2)
				}
			})
			if t.Failed() {
				return
			}
		}
	}
}
