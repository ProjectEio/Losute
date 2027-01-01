package discovery

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/pion/stun/v4"
	localstun "losute/pkg/stun"
)

func probeUDPServer(ctx context.Context, u *stun.URI, ipv6 bool) (netip.Addr, time.Duration, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, stunProbeTimeout)
	defer cancel()
	family, network := "ip4", "udp4"
	if ipv6 {
		family, network = "ip6", "udp6"
	}
	addrs, err := net.DefaultResolver.LookupNetIP(probeCtx, family, u.Host)
	if err != nil || len(addrs) == 0 {
		return netip.Addr{}, 0, false
	}
	ip := addrs[0].Unmap()
	if !usableServer(u.Host, ip, ipv6) {
		return netip.Addr{}, 0, false
	}
	var d net.Dialer
	conn, err := d.DialContext(probeCtx, network, net.JoinHostPort(ip.String(), strconv.Itoa(u.Port)))
	if err != nil {
		return ip, 0, false
	}
	defer conn.Close()
	stop := context.AfterFunc(probeCtx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := probeCtx.Deadline()
	_ = conn.SetDeadline(deadline)
	tx := localstun.NewTxID()
	start := time.Now()
	if _, err := conn.Write(localstun.BuildBindingRequest(tx)); err != nil {
		return ip, 0, false
	}
	var buf [1500]byte
	n, err := conn.Read(buf[:])
	if err != nil {
		return ip, 0, false
	}
	got, mapped, err := localstun.ParseBindingResponse(buf[:n])
	if err != nil || got != tx || mapped.Port == 0 || (mapped.IP.To4() == nil) != ipv6 || !mapped.IP.IsGlobalUnicast() {
		return ip, 0, false
	}
	return ip, time.Since(start), true
}

// Warm samples a bounded number of configured STUN servers per pass. A
// network with no replies rotates through the pool rather than sweeping it
// all on startup. Health, RTT and cooldown state belong to this family only.
func (p *Pool) Warm(ctx context.Context, ipv6 bool) {
	if len(p.udp) <= maxActiveUDPSTUN {
		return
	}
	cursor := 0
	first := true
	for ctx.Err() == nil {
		p.mu.Lock()
		var batch []int
		now := time.Now()
		for i := 0; i < len(p.udp) && len(batch) < stunProbeBatch; i++ {
			idx := cursor
			cursor = (cursor + 1) % len(p.udp)
			e := p.udp[idx]
			if !(first && e.ok) && !now.Before(e.backoffUntil) {
				batch = append(batch, idx)
			}
		}
		p.mu.Unlock()
		first = false
		var workers sync.WaitGroup
		for _, idx := range batch {
			workers.Go(func() {
				ip, delay, ok := probeUDPServer(ctx, p.udp[idx].uri, ipv6)
				if ctx.Err() == nil {
					p.RecordUDP(idx, ip, delay, ok)
				}
			})
		}
		workers.Wait()
		delay := stunRefreshEvery
		if p.HealthyUDP() < stunProbeTarget {
			delay = stunBaseBackoff
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}
