package netsim

import (
	"reflect"
	"testing"

	"losute/pkg/route"
)

func TestLabScenarios(t *testing.T) {
	for _, scene := range Scenarios {
		c := DefaultConfig()
		c.Scenario = scene
		if scene == "symmetric" {
			for i := range c.NAT {
				c.NAT[i] = NATSymmetricRandom
				c.IPv6[i] = false
			}
		}
		l, err := NewLab(c)
		if err != nil {
			t.Fatal(err)
		}
		brakes, dup := 0, 0
		for range 60 {
			l.Step()
			for _, e := range l.Edges {
				if e.Plan.Brake {
					brakes++
				}
				if e.Plan.Duplicate {
					dup++
				}
			}
		}
		connected, received, repairs, switches := 0, 0, 0, 0
		for _, e := range l.Edges {
			if e.Plan.Primary != "" || e.Via != "" {
				connected++
			}
			if e.Received > e.Sent {
				t.Fatal("delivered duplicate")
			}
			if scene == "blocked" && e.Plan.Primary != "tcp6" {
				t.Fatal("TCP not used")
			}
			received += e.Received
			repairs += e.Recovered
			switches += e.Switches
		}
		want := 6
		if scene == "symmetric" {
			want = 0
		}
		if scene == "offline" {
			want = 3
		}
		if connected != want {
			t.Fatalf("%s: got %d connected edges, want %d", scene, connected, want)
		}
		if scene == "clean" && (repairs != 0 || received != 8640) {
			t.Fatal("clean path loss")
		}
		if scene == "burst" && (repairs == 0 || dup == 0 || received < 8000) {
			t.Fatal("missing burst protection")
		}
		if scene == "switch" && switches == 0 {
			t.Fatal("no failover")
		}
		if scene == "congested" && (brakes == 0 || received < 6000) {
			t.Fatal("no congestion brake")
		}
		t.Logf("%s: %d/6 reachable, %d/8640 datagrams received, %d shards repaired, %d switches, %d brakes", scene, connected, received, repairs, switches, brakes)
	}
}

func TestNATMatrix(t *testing.T) {
	for i, a := range NATs {
		for j, b := range NATs {
			c := DefaultConfig()
			c.NAT[0] = a
			c.NAT[1] = b
			c.IPv6 = [4]bool{}
			l, err := NewLab(c)
			if err != nil {
				t.Fatal(err)
			}
			lo, hi := min(i, j), max(i, j)
			// Birthday paradox + sequential prediction bridge PortRestricted <-> Symmetric
			// and Symmetric-Seq <-> Symmetric-Seq; Rainbow and Random-vs-Random remain indirect.
			want := !(hi == 6 && lo >= 2 || lo >= 4 && hi >= 5)
			if l.Edges[0].reachable[1] != want {
				t.Errorf("UDP4 %v %v = %v", a, b, !want)
			}
		}
	}
}

func TestDynamicMappingCycle(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "rebind"
	c.NAT = [4]NATType{NATRainbow, NATFullCone, NATRestrictedCone, NATSymmetricRandom}
	c.IPv6 = [4]bool{true, true, true, false}
	l, err := NewLab(c)
	if err != nil {
		t.Fatal(err)
	}
	old := l.dynamic.mapped[0]
	for i := range 40 {
		l.Step()
		phase := i % 20
		if (l.dynamic.mapped[0] == nil) != (phase == 4 || phase == 5) || (l.dynamic.mapped[3] == nil) != (phase == 12 || phase == 13) {
			t.Fatal("bad binding state", i)
		}
		if l.pairs[0][1].Plan.Primary == "" || l.pairs[0][3].Plan.Primary != "" {
			t.Fatal("bad family selection", i)
		}
		if phase == 6 {
			cur := l.dynamic.mapped[0]
			if cur.String() == old.String() || !l.pairs[0][1].reachable[1] {
				t.Fatal("failed to rebuild mapping", old, cur)
			}
			old = cur
		}
	}
}

func TestDeterministic(t *testing.T) {
	c := DefaultConfig()
	a, _ := NewLab(c)
	b, _ := NewLab(c)
	for range 5 {
		a.Step()
		b.Step()
	}
	if !reflect.DeepEqual(a.Edges[0].History, b.Edges[0].History) {
		t.Fatal("different seeded runs")
	}
	a.Paused = true
	a.Step()
	if a.Seconds != 5 {
		t.Fatal("pause did not hold")
	}
}

func TestConstrainedThroughput(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "clean"
	c.Relay = false
	c.Bandwidth = 128
	c.Load = 80
	count := func(multi bool) Results {
		c.FEC, c.Multi = multi, multi
		l, err := NewLab(c)
		if err != nil {
			t.Fatal(err)
		}
		for range 20 {
			l.Step()
		}
		var result Results
		result.Add(l)
		return result
	}
	single, adaptive := count(false), count(true)
	if adaptive.Received <= single.Received || adaptive.Received < 9300 || adaptive.Timely < 8500 || adaptive.Percentile(.99) > 120 {
		t.Fatalf("single %d vs adaptive %d, timely %d, P99 %d", single.Received, adaptive.Received, adaptive.Timely, adaptive.Percentile(.99))
	}
}

func TestPooledResults(t *testing.T) {
	var r Results
	good := &Edge{Received: 99, Sent: 100, Timely: 99, WireBytes: 500}
	good.latency[25] = 99
	slow := &Edge{Received: 1, Sent: 100, WireBytes: 500}
	slow.latency[200] = 1
	r.Add(&Lab{Edges: []*Edge{good}})
	r.Add(&Lab{Edges: []*Edge{slow}})
	if r.Sent != 200 || r.Received != 100 || r.Timely != 99 || r.WireBytes != 1000 ||
		r.Percentile(.99) != 25 || r.Percentile(1) != 200 || r.Percentile(0) != 25 {
		t.Fatal("biased multi-run results")
	}
}

func TestFeedbackUnderChangingCapacity(t *testing.T) {
	for _, scene := range []string{"burst", "volatile"} {
		c := DefaultConfig()
		c.Scenario = scene
		c.Relay = false
		var r Results
		for _, seed := range []int64{7, 55, 209} {
			c.Seed = seed
			lab, err := NewLab(c)
			if err != nil {
				t.Fatal(err)
			}
			for range 60 {
				lab.Step()
			}
			r.Add(lab)
			for _, e := range lab.Edges {
				var timely, wire int
				for _, p := range e.History {
					if p.Timely > p.Received || p.Received > p.Sent {
						t.Fatal("invalid per-second counts")
					}
					timely += p.Timely
					wire += p.WireBytes
				}
				if e.Timely != timely || e.WireBytes != int64(wire) {
					t.Fatal("history differs from totals")
				}
			}
		}
		if r.Received*100 < r.Sent*98 || r.Timely*100 < r.Sent*93 || r.WireBytes > int64(r.Sent)*3*(PayloadBytes+route.FrameOverhead) {
			t.Fatalf("%s received=%d timely=%d sent=%d tx=%d", scene, r.Received, r.Timely, r.Sent, r.WireBytes)
		}
	}
}

func TestMemberRoutingBehindNAT(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "clean"
	c.IPv6 = [4]bool{}
	c.NAT = [4]NATType{NATSymmetricRandom, NATOpen, NATOpen, NATSymmetricRandom}
	if !c.Relay {
		t.Fatal("relay must be enabled by default")
	}
	lab, err := NewLab(c)
	if err != nil {
		t.Fatal(err)
	}
	lab.Step()
	edge := lab.pairs[0][3]
	if edge.Plan.Primary != "" || edge.Via == "" || edge.Relayed != c.Load {
		t.Fatal("missing one-hop path")
	}
	via := edge.Via
	lab.Config.Helpers[via[0]-'A'] = false
	lab.Step()
	if edge.Via == "" || edge.Via == via {
		t.Fatal("helper withdrawal not honored")
	}
	lab.Config.Relay = false
	lab.Step()
	lab.Finish()
	if edge.Via != "" || edge.Received != 2*c.Load || edge.History[2].Received != 0 {
		t.Fatalf("relay disabled but got %d", edge.Received)
	}
	if edge.WireBytes != int64(4*c.Load*(PayloadBytes+route.RelayOverhead+route.FrameOverhead)) {
		t.Fatal("must account both hops", edge.WireBytes)
	}
	lab.Config.Relay = true
	lab.Config.Helpers = [4]bool{true, false, false, true}
	lab.Step()
	if edge.Via != "" {
		t.Fatal("endpoint used as own relay")
	}
}

func TestJitteredHighBandwidthRamp(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "clean"
	c.NAT = [4]NATType{NATFullCone, NATFullCone, NATFullCone, NATFullCone}
	c.IPv6 = [4]bool{false, false, false, false}
	c.Multi = false
	c.FEC = false
	c.Relay = false
	c.Jitter = 15
	c.Bandwidth = 20000 // 20 Mbps single UDP4 path
	c.Load = 2000       // ~6.5 Mbps offered per edge (~808 KB/s > InitialRate 64 KB/s)
	lab, err := NewLab(c)
	if err != nil {
		t.Fatal(err)
	}
	for range 12 {
		lab.Step()
	}
	e := lab.Edges[0]
	last := e.History[len(e.History)-1]
	rateMbps := e.Samples[1].Rate * 8 / 1e6
	t.Logf("jitter=%dms bw=%dkbps load=%d/s: last received=%d/%d dropped=%d rate=%.2f Mbps P95=%.1fms",
		c.Jitter, c.Bandwidth, c.Load, last.Received, last.Sent, last.Dropped, rateMbps, last.P95)
	if last.Received*100 < last.Sent*85 || rateMbps < 5.0 {
		t.Fatalf("wireless jitter stalled high-bandwidth ramp: received=%d/%d rate=%.2f Mbps", last.Received, last.Sent, rateMbps)
	}
}
