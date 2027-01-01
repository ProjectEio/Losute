package netsim

import (
	"reflect"
	"testing"
	"time"
)

func newStressLab(t testing.TB, c Config) *Lab {
	t.Helper()
	l, err := NewLab(c)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func BenchmarkLabStep(b *testing.B) {
	for _, scenario := range []string{"mixed", "chaos"} {
		b.Run(scenario, func(b *testing.B) {
			c := DefaultConfig()
			c.Scenario = scenario
			l := newStressLab(b, c)
			b.ReportAllocs()
			for b.Loop() {
				l.Step()
			}
		})
	}
}

func TestRelayHandoverAndPartition(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "handover"
	l := newStressLab(t, c)
	ad := l.pairs[0][3]
	for sec := range 20 {
		l.Step()
		want := ""
		switch {
		case sec < 5, sec >= 12 && sec < 16:
			want = "B"
		case sec < 10:
			want = "C"
		}
		if ad.Via != want || (ad.Plan.Primary != "") != (sec >= 16) {
			t.Fatalf("t=%d: via %q want %q, direct=%s", sec, ad.Via, want, ad.Plan.Primary)
		}
	}
	l.Finish()
	for sec, pt := range ad.History {
		want := c.Load
		if sec == 10 || sec == 11 {
			want = 0
		}
		if pt.Received != want {
			t.Fatal(sec, pt)
		}
	}
}

func TestProbeOnlyAndMissingFeedback(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "blackhole"
	l := newStressLab(t, c)
	ad := l.pairs[0][3]
	via := false
	for sec := range 20 {
		l.Step()
		if sec >= 2 && sec < 14 {
			if !ad.probes[0].Up {
				t.Fatal("unintended heartbeat outage")
			}
			via = via || ad.Via != ""
		}
	}
	if !via || l.Stress.Stalls < 2 || ad.Via != "" || ad.Plan.Primary == "" || ad.History[19].Received != c.Load {
		t.Fatal("payload blackhole did not reroute and recover", l.Stress)
	}
	c.Scenario = "feedback"
	l = newStressLab(t, c)
	for range 20 {
		l.Step()
	}
	if l.Stress.MissingReports < 100 || l.Stress.Stalls != 0 {
		t.Fatal("missing != zero", l.Stress)
	}
}

func TestSharedQueueAndGuard(t *testing.T) {
	now := time.Unix(10, 0)
	var q sharedUplink
	for i := 1; i <= 2; i++ {
		if end, ok := q.admit(now, 400, 80); !ok || end.Sub(now) != time.Duration(i)*40*ms {
			t.Fatal("shared serializer", end)
		}
	}
	if _, ok := q.admit(now, 1, 80); ok {
		t.Fatal("no tail drop")
	}
	if end, ok := q.admit(now, 5000, 0); !ok || !end.Equal(now) {
		t.Fatal("unlimited queue retained debt")
	}
	c := DefaultConfig()
	c.Scenario = "shared"
	l := newStressLab(t, c)
	for range 20 {
		l.Step()
		for _, v := range l.Nodes {
			if v.QueueMS > 80 {
				t.Fatal("queue overflow", v)
			}
		}
		for _, e := range l.Edges {
			if l.Nodes[e.A].Guard && e.Plan.Primary != "" && (!e.Plan.Brake || e.Plan.M != 0 || e.Plan.Duplicate) {
				t.Fatal("published plan ignored sender congestion", e.ID, e.Plan)
			}
		}
	}
	if l.Stress.SharedDrops == 0 || l.Stress.GuardWindows == 0 {
		t.Fatal(l.Stress)
	}
	c.Scenario = "partition"
	c.UplinkKbps = 100
	c.Helpers = [4]bool{false, true, false, false}
	l = newStressLab(t, c)
	for range 4 {
		l.Step()
	}
	if l.Nodes[1].SharedDrops == 0 || l.Nodes[1].Forwarded == 0 {
		t.Fatal("helper did not contend with local traffic", l.Nodes)
	}
}

func TestUnlimitedForwardingAtLoad(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "partition"
	c.Load = 400
	if c.UplinkKbps != 0 || c.RelayKbps != 0 {
		t.Fatal("fixed limit")
	}
	run := func(limit int) Results {
		c.RelayKbps = limit
		l := newStressLab(t, c)
		for range 10 {
			l.Step()
		}
		l.Finish()
		var r Results
		r.Add(l)
		return r
	}
	open, limited := run(0), run(1024)
	if open.Rejected != 0 || limited.Rejected == 0 || open.Forwarded < 3000 || open.Received <= limited.Received {
		t.Fatalf("open %d/%d limited %d/%d", open.Forwarded, open.Rejected, limited.Forwarded, limited.Rejected)
	}
	c.RelayKbps = 1
	l := newStressLab(t, c)
	l.Step()
	if l.Stress.Rejected == 0 {
		t.Fatal("unlimited when capped")
	}
	rejected := l.Stress.Rejected
	l.Config.RelayKbps = 0
	l.Step()
	if l.Stress.Rejected != rejected || l.pairs[0][3].Via == "" {
		t.Fatal("old budget survived removal")
	}
	c.Bandwidth, c.UplinkKbps, c.RelayKbps = 2000000, 3000000, 4000000
	newStressLab(t, c)
	for i := range 3 {
		bad := c
		fields := []*int{&bad.Bandwidth, &bad.UplinkKbps, &bad.RelayKbps}
		*fields[i] = -1
		if _, err := NewLab(bad); err == nil {
			t.Fatal("negative limit")
		}
	}
}

func TestChaosReplayAndRecovery(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "chaos"
	a, b := newStressLab(t, c), newStressLab(t, c)
	for sec := range 65 {
		a.Step()
		b.Step()
		if a.Nodes != b.Nodes || a.Stress != b.Stress {
			t.Fatal("non-deterministic", sec)
		}
		for _, e := range a.Edges {
			if len(e.History) > 60 || (e.Via != "" && (int(e.Via[0]-'A') == e.A || int(e.Via[0]-'A') == e.B)) {
				t.Fatal("loop or unbounded state", e.ID)
			}
			if sec%20 == 11 && e.B == 3 && (e.Via != "" || e.Plan.Primary != "") {
				t.Fatal("D still reachable during partition")
			}
			if sec%20 == 19 && e.History[len(e.History)-1].Received == 0 {
				t.Fatal("no recovery", e.ID)
			}
		}
	}
	a.Finish()
	b.Finish()
	if a.Stress.MissingReports == 0 || a.Stress.SharedDrops == 0 || a.Stress.Stalls == 0 || a.Stress.Forwarded == 0 {
		t.Fatal(a.Stress)
	}
	for i, e := range a.Edges {
		if !reflect.DeepEqual(e.History, b.Edges[i].History) {
			t.Fatal("replay", e.ID)
		}
		for _, pt := range e.History {
			if pt.Timely > pt.Received || pt.Received > pt.Sent || pt.P95 > pt.P99 || pt.P99 > 250 {
				t.Fatal(e.ID, pt)
			}
		}
	}
}

func TestExtremeFaultMatrix(t *testing.T) {
	for i, typ := range NATs {
		c := DefaultConfig()
		c.Scenario = "chaos"
		c.Seed = int64(i + 100)
		c.NAT = [4]NATType{typ, NATs[(i+3)%len(NATs)], NATOpen, NATSymmetricRandom}
		c.IPv6 = [4]bool{i%2 == 0, true, false, i%3 == 0}
		c.Loss, c.Jitter, c.UplinkKbps, c.RelayKbps, c.Load = 35, 500, 128, 64, 90
		l := newStressLab(t, c)
		for range 20 {
			l.Step()
		}
		l.Finish()
		var r Results
		r.Add(l)
		if r.Timely > r.Received || r.Received > r.Sent || r.Sent != 20*6*c.Load || r.Percentile(1) > 250 {
			t.Fatal(i)
		}
		c.Loss = 100
		l = newStressLab(t, c)
		l.Step()
		for _, e := range l.Edges {
			if e.Plan.Primary != "" || e.Via != "" || e.Received != 0 {
				t.Fatal("unreachable path", i, e.ID)
			}
		}
	}
}

func TestHighRateBatchAndRoaming(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "clean"
	c.Load = 2000
	l := newStressLab(t, c)
	l.Step()
	if l.Edges[0].Sent != c.Load {
		t.Fatal("batch load truncated")
	}
	c = DefaultConfig()
	c.Scenario = "roaming"
	l = newStressLab(t, c)
	for sec := range 20 {
		l.Step()
		e := l.pairs[0][1]
		if sec == 4 && e.Plan.Primary != "udp4" {
			t.Fatal("IPv4 fallback", e.Plan)
		}
		if sec == 11 && e.Plan.Primary != "tcp6" {
			t.Fatal("TCP6 fallback", e.Plan)
		}
		if sec == 19 && (len(e.Plan.Paths) < 2 || !e.probes[0].Up || !e.probes[1].Up) {
			t.Fatal("dual stack recovery")
		}
	}
}

func TestFeedbackRunsIndependentlyOfPayloadRate(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "feedback"
	var expected int
	for _, load := range []int{24, 1, 2, 3, 6, 7, 83} {
		c.Load = load
		l := newStressLab(t, c)
		for range 20 {
			l.Step()
		}
		if expected == 0 {
			expected = l.Stress.MissingReports
		}
		if l.Stress.MissingReports != expected {
			t.Errorf("load=%d changes feedback cadence: got %d want %d", load, l.Stress.MissingReports, expected)
		}
	}
}

func TestPathVectorChain(t *testing.T) {
	c := DefaultConfig()
	c.Scenario = "chain"
	l := newStressLab(t, c)
	ad := l.pairs[0][3]
	for second := range 20 {
		l.Step()
		verifyWindow(t, l)
		want := ""
		switch {
		case second < 8:
			want = "BC"
		case second >= 11 && second < 16:
			want = "C"
		}
		if ad.Via != want || (ad.Plan.Primary != "") != (second >= 16) {
			t.Fatalf("%ds %s via %q want %q", second, ad.ID, ad.Via, want)
		}
	}
	verifyTrial(t, l)
	for second, w := range ad.History {
		want := c.Load
		if second >= 8 && second < 11 {
			want = 0
		}
		if w.Received != want {
			t.Fatalf("%ds delivery %d want %d", second, w.Received, want)
		}
	}
	c.Helpers[1] = false
	l = newStressLab(t, c)
	l.Step()
	if e := l.pairs[0][3]; e.Received > 0 || e.Via != "" {
		t.Fatal("unwilling relay accepted traffic")
	}
}
