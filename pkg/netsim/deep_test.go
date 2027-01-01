package netsim

import (
	"bytes"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"
	"time"
)

func deepRun(t *testing.T) {
	t.Helper()
	if os.Getenv("LOSUTE_DEEP") != "1" {
		t.Skip("set LOSUTE_DEEP=1 for exhaustive simulations")
	}
}

// Derive the expected route from NAT behavior, independently of path scoring.
// Flood a four-node graph independently from each endpoint. This also
// covers rooms that need both remaining members to be connected.
func TestDeepTopology(t *testing.T) {
	deepRun(t)
	if len(NATs) != 7 {
		t.Fatal("update the NAT oracle for the new type")
	}
	c := DefaultConfig()
	c.Scenario = "clean"
	c.Load = 1
	var direct, via, blocked, full, chained int
	for code := range 7 * 7 * 7 * 7 {
		var nat [4]int
		x := code
		for i := range nat {
			nat[i] = x % 7
			x /= 7
			c.NAT[i] = NATs[nat[i]]
		}
		for mask := range 16 {
			for i := range c.IPv6 {
				c.IPv6[i] = mask&(1<<i) != 0
			}
			can := func(a, b int) bool {
				if c.IPv6[a] && c.IPv6[b] {
					return true
				}
				lo, hi := min(nat[a], nat[b]), max(nat[a], nat[b])
				return !(hi == 6 && lo >= 2 || lo >= 4 && hi >= 5)
			}
			l := newStressLab(t, c)
			l.Step()
			l.Finish()
			ok := true
			for _, e := range l.Edges {
				var seen [4]bool
				seen[e.A] = true
				for range 3 {
					for i := range seen {
						if !seen[i] {
							continue
						}
						for j := range seen {
							seen[j] = seen[j] || can(i, j)
						}
					}
				}
				reachable := seen[e.B]
				if (e.Plan.Primary != "") != can(e.A, e.B) || (e.Received == 1) != reachable || (e.Via != "") != (reachable && !can(e.A, e.B)) {
					t.Fatalf("NAT=%v IPv6=%04b pair=%s primary=%s via=%s delivered=%d want=%t", nat, mask, e.ID, e.Plan.Primary, e.Via, e.Received, reachable)
				}
				if e.Via != "" {
					verifyRoute(t, l, e, can)
					if len(e.Via) > 1 {
						chained++
					}
					via++
				} else if reachable {
					direct++
				} else {
					blocked++
					ok = false
				}
			}
			if ok {
				full++
			}
		}
	}
	t.Logf("rooms=%d fully_connected=%d pairs=%d direct=%d via=%d chained=%d unreachable=%d", 7*7*7*7*16, full, direct+via+blocked, direct, via, chained, blocked)
}

func verifyRoute(t *testing.T, l *Lab, e *Edge, can func(int, int) bool) {
	t.Helper()
	var visited [4]bool
	visited[e.A], visited[e.B] = true, true
	last := e.A
	for _, name := range e.Via {
		via := int(name - 'A')
		if !l.Config.Relay || via < 0 || via >= 4 || visited[via] || !l.Config.Helpers[via] || !can(last, via) {
			t.Fatalf("invalid route %s via %s at t=%d seed=%d", e.ID, e.Via, l.Seconds, l.Config.Seed)
		}
		last, visited[via] = via, true
	}
	if !can(last, e.B) {
		t.Fatal("unreachable final hop", e.ID, e.Via)
	}
}

func verifyWindow(t *testing.T, l *Lab) {
	t.Helper()
	for _, e := range l.Edges {
		if len(e.History) != min(60, l.Seconds) || e.Timely > e.Received || e.Received > e.Sent || e.Relayed > e.Sent {
			t.Fatalf("bad totals, case=%s seed=%d t=%d pair=%s", l.Config.Scenario, l.Config.Seed, l.Seconds, e.ID)
		}
		if e.Via != "" {
			verifyRoute(t, l, e, func(i, j int) bool { return l.pairs[i][j].Plan.Primary != "" })
		}
		for _, v := range e.Plan.Paths {
			if !v.Up || v.Stalled || !(v.Loss >= 0 && v.Loss <= 1 && v.Rate > 0 && v.Queue >= 0 && v.RTT >= 0) || math.IsInf(v.Rate, 0) {
				t.Fatalf("invalid active path at %d: %+v", l.Seconds, v)
			}
		}
		for _, ev := range e.pending {
			// All profiles have bounded queues and at most one TCP retry.
			if ev.at.Before(ev.tx) || ev.at.Sub(ev.tx) > 2*time.Second {
				t.Fatalf("invalid flight duration %s", ev.at.Sub(ev.tx))
			}
		}
	}
	for _, n := range l.Nodes {
		if !(n.QueueMS >= 0 && n.QueueMS <= 80) {
			t.Fatal(n)
		}
	}
}

func verifyTrial(t *testing.T, l *Lab) Results {
	t.Helper()
	var r, again Results
	l.Finish()
	r.Add(l)
	l.Finish()
	again.Add(l)
	legBudget := 0
	for _, e := range l.Edges {
		legBudget += e.relayHops
	}
	if r != again || len(l.forward) != 0 || r.Forwarded+r.Rejected > legBudget || legBudget < r.Relayed || legBudget > 2*r.Relayed {
		t.Fatal("incorrect final drain")
	}
	var count int
	for _, n := range &r.hist {
		count += n
	}
	if count != r.Received {
		t.Fatal("delay histogram does not match deliveries")
	}
	for _, e := range l.Edges {
		var sent, delivered, timely, recovered int
		var wire int64
		for _, p := range e.History {
			if p.Timely > p.Received || p.Received+p.Dropped > p.Sent || !(p.P95 >= 0 && p.P95 <= p.P99 && p.P99 <= 250) || p.Goodput != float64(p.Received*PayloadBytes*8)/1000 {
				t.Fatalf("invalid point, %s seed=%d edge=%s %+v", l.Config.Scenario, l.Config.Seed, e.ID, p)
			}
			sent += p.Sent
			delivered += p.Received
			timely += p.Timely
			recovered += p.Recovered
			wire += int64(p.WireBytes)
		}
		if l.Seconds <= 60 && (sent != e.Sent || delivered != e.Received || timely != e.Timely || recovered != e.Recovered || wire != e.WireBytes) {
			t.Fatalf("accounting mismatch, seed=%d edge=%s", l.Config.Seed, e.ID)
		}
	}
	return r
}

// Reproducible workload mix. Vary the offered rate, caps, supplemental
// impairments, address families and policy without peeking at the outcome.
func TestDeepMixedProfiles(t *testing.T) {
	deepRun(t)
	var total Results
	for _, scene := range Scenarios {
		for i := range 32 {
			c := DefaultConfig()
			c.Scenario = scene
			c.Seed = int64(701 + i)
			c.Load = [...]int{1, 3, 6, 24, 61, 80, 137, 500}[i%8]
			c.Bandwidth = [...]int{0, 64, 128, 2048}[(i/2)%4]
			c.UplinkKbps = [...]int{0, 150, 500, 4000}[(i/8+i)%4]
			c.RelayKbps = [...]int{0, 8, 256, 0}[(i/4)%4]
			c.Loss = [...]int{0, 3, 20, 80}[i/8]
			c.Jitter = [...]int{0, 5, 45, 500}[(i/4+i)%4]
			c.Multi, c.FEC, c.Relay = i&8 == 0, i&1 == 1, i&2 == 0
			for j := range c.NAT {
				c.Helpers[j] = i&(1<<j) != 0
				c.IPv6[j] = (i+j)%3 != 0
				c.NAT[j] = NATs[(i+j*3)%len(NATs)]
				if scene == "symmetric" {
					c.NAT[j] = NATSymmetricRandom
					c.IPv6[j] = false
				}
			}
			l := newStressLab(t, c)
			for range 20 {
				l.Step()
				verifyWindow(t, l)
			}
			r := verifyTrial(t, l)
			if !c.Relay && r.Relayed != 0 || !c.FEC && r.Recovered != 0 || c.RelayKbps == 0 && r.Rejected != 0 {
				t.Fatalf("policy violation %+v", c)
			}
			total.Add(l)
		}
	}
	t.Logf("cases=%d sent=%d received=%d timely=%d relayed=%d forwarded=%d", 32*len(Scenarios), total.Sent, total.Received, total.Timely, total.Relayed, total.Forwarded)
}

func TestDeepRecoverySoak(t *testing.T) {
	deepRun(t)
	c := DefaultConfig()
	c.Seed = 731
	l := newStressLab(t, c)
	peakPending, peakForward := 0, 0
	var wire int64
	for second := range 3600 {
		phase := second % 60
		switch phase {
		case 0:
			l.Config = c
			l.Config.Scenario = "chaos"
		case 20:
			l.Config.UplinkKbps = 128
			l.Config.Load = 180
			l.Config.RelayKbps = 48
		case 30:
			l.Config.Relay = false
			l.Config.Loss = 100
		case 33:
			l.Config = c
			l.Config.Scenario = "handover"
			l.Config.Helpers[1] = false
		case 40:
			l.Config = c
			l.Config.Scenario = "blackhole"
		case 55:
			l.Config = c
			l.Config.Scenario = "clean"
		}
		l.Step()
		verifyWindow(t, l)
		for _, n := range l.Nodes {
			wire += int64(n.WireBytes)
		}
		peakForward = max(peakForward, len(l.forward))
		for _, e := range l.Edges {
			peakPending = max(peakPending, len(e.pending))
			pt := e.History[len(e.History)-1]
			if phase >= 30 && phase < 33 && (pt.Received != 0 || e.Plan.Primary != "" || e.Via != "") {
				t.Fatal("delivery during total outage", second, e.ID)
			}
			if phase == 59 && (e.Plan.Primary == "" || pt.Received != c.Load || e.Via != "") {
				t.Fatalf("failed clean recovery t=%d %s %+v", second, e.ID, pt)
			}
		}
	}
	r := verifyTrial(t, l)
	if r.WireBytes != wire {
		t.Fatalf("node TX=%d pair TX=%d", wire, r.WireBytes)
	}
	t.Logf("virtual_seconds=%d sent=%d received=%d timely=%d peak_pending_per_pair=%d peak_forward=%d", l.Seconds, r.Sent, r.Received, r.Timely, peakPending, peakForward)
}

// Room totals can hide one member with long pauses. For each edge/trial
// retain the longest run of whole, uncovered send windows. Finalize late
// second hops before scanning all 60 origin windows.
func TestDeepTailWindows(t *testing.T) {
	deepRun(t)
	const firstSeed, runs, seconds = 9301, 100, 60
	var report bytes.Buffer
	fmt.Fprintln(&report, "scenario,policy,first_seed,runs,seconds_per_run,packets_per_second_per_pair,pair_trials,sent,received,within_80ms,delivery_pct,within_80ms_pct,latency_p99_ms,pair_timely_p05_pct,no_delivery_run_p95_s,no_delivery_run_max_s,no_timely_run_p95_s,no_timely_run_max_s,switches,stalls,missing_reports,latency_p95_ms,wire_bytes,recovered,relayed,forwarded,shared_drops")
	for _, scene := range []string{"blackhole", "chaos", "shared", "feedback", "handover", "burst", "volatile", "roaming", "chain"} {
		for _, adaptive := range []bool{false, true} {
			c := DefaultConfig()
			c.Scenario = scene
			c.Multi, c.FEC, c.Relay = adaptive, adaptive, adaptive
			var gaps, late, perPair []int
			var total Results
			for seed := int64(firstSeed); seed < firstSeed+runs; seed++ {
				c.Seed = seed
				l := newStressLab(t, c)
				for range seconds {
					l.Step()
				}
				verifyTrial(t, l)
				total.Add(l)
				for _, e := range l.Edges {
					gap, stale, longest, slow := 0, 0, 0, 0
					for _, p := range e.History {
						if p.Received == 0 {
							gap++
						} else {
							gap = 0
						}
						if p.Timely == 0 {
							stale++
						} else {
							stale = 0
						}
						longest = max(longest, gap)
						slow = max(slow, stale)
					}
					if slow < longest || longest > seconds {
						t.Fatalf("bad gap %s/%s seed=%d", scene, e.ID, seed)
					}
					gaps = append(gaps, longest)
					late = append(late, slow)
					perPair = append(perPair, e.Timely)
				}
			}
			slices.Sort(gaps)
			slices.Sort(late)
			slices.Sort(perPair)
			p95 := (95*len(gaps) - 1) / 100
			p05 := (5*len(gaps) - 1) / 100
			policy := "single"
			if adaptive {
				policy = "adaptive"
			}
			percent := func(n, total int) string { return fmt.Sprintf("%.2f", 100*float64(n)/float64(total)) }
			fields := []any{
				scene, policy, firstSeed, runs, seconds, c.Load, len(gaps),
				total.Sent, total.Received, total.Timely,
				percent(total.Received, total.Sent), percent(total.Timely, total.Sent),
				total.Percentile(.99), percent(perPair[p05], seconds*c.Load),
				gaps[p95], gaps[len(gaps)-1], late[p95], late[len(late)-1],
				total.Switches, total.Stalls, total.MissingReports, total.Percentile(.95),
				total.WireBytes, total.Recovered, total.Relayed, total.Forwarded, total.SharedDrops,
			}
			start := report.Len()
			for i, value := range fields {
				if i > 0 {
					report.WriteByte(',')
				}
				fmt.Fprint(&report, value)
			}
			t.Log(string(report.Bytes()[start:]))
			report.WriteByte('\n')
		}
	}
	if os.Getenv("LOSUTE_UPDATE_RESULTS") == "1" {
		if err := os.MkdirAll("../../bin", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile("../../bin/deep-results.csv", report.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
	}
}
