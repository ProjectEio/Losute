package route

import (
	"bytes"
	"testing"
	"time"
)

func TestMTUShardWidths(t *testing.T) {
	for _, tc := range []struct{ limit, size, k int }{
		{1414, 1200, 1}, {1414, 1414, 1}, {1414, 1415, 2}, {1394, MaxPayload, 2},
		{MaxPayload, MaxPayload, 1}, {490, MaxPayload, 4}, {490, maxWirePayload, 4},
	} {
		var pacer Pacer
		path := Sample{Name: "udp4", Up: true, ShardBytes: tc.limit}
		p := Plan{Primary: path.Name, K: 1, Paths: []Sample{path}}
		data := bytes.Repeat([]byte{0xa1}, tc.size)
		packets, err := pacer.Schedule(p, time.Now(), 1, data)
		if err != nil || len(packets) != tc.k {
			t.Fatalf("%+v: got %d packets, %v", tc, len(packets), err)
		}
		var decoder Decoder
		var got []byte
		for _, pkt := range packets {
			if len(pkt.Frame) > tc.limit+ShardHeader {
				t.Fatal("packet exceeded path limit")
			}
			got, _ = decoder.Push(pkt.Frame)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("bad reassembly for %+v", tc)
		}
	}
}

func TestMTUMixedPaths(t *testing.T) {
	now := time.Now()
	wide := Sample{Name: "udp4", Up: true, ShardBytes: 1414, RTT: 10}
	narrow := Sample{Name: "udp6", Up: true, ShardBytes: 1174, RTT: 12}
	p := Plan{Primary: wide.Name, Secondary: narrow.Name, K: 1, Paths: []Sample{wide, narrow}}
	data := make([]byte, 1300)
	var pacer Pacer
	pkts, err := pacer.Schedule(p, now, 1, data)
	if err != nil || len(pkts) != 1 || pkts[0].Path != wide.Name {
		t.Fatalf("wide path: %d, %v", len(pkts), err)
	}
	if _, ok := pacer.Reassign(pkts[0], narrow, now); ok {
		t.Fatal("oversize handoff")
	}
	for _, full := range []bool{false, true} {
		// Either no writer slots or pacing debt on the wide path.
		var s Pacer
		s.paths[0] = reservation{name: wide.Name, next: now.Add(time.Second)}
		slots := func(name string) int {
			if full && name == wide.Name {
				return 0
			}
			return 2
		}
		out, e := s.ScheduleInto(nil, p, now, 2, data, slots)
		if e != nil || len(out) != 2 {
			t.Fatalf("busy wide path: %d, %v", len(out), e)
		}
		for _, pkt := range out {
			if pkt.Path != narrow.Name || len(pkt.Frame) > narrow.ShardLimit()+ShardHeader {
				t.Fatal("bad fallback")
			}
		}
	}
	p.M, p.Duplicate = 1, true
	pkts, err = pacer.Schedule(p, now, 3, data)
	if err != nil || len(pkts) < 3 {
		t.Fatalf("no repair: %d, %v", len(pkts), err)
	}
	for _, pkt := range pkts {
		if len(pkt.Frame) > narrow.ShardLimit()+ShardHeader {
			t.Fatal("repair too large")
		}
	}
}

func TestMTUScarceSlots(t *testing.T) {
	p := Plan{Primary: "udp4", K: 1, M: 1, Paths: []Sample{{Name: "udp4", ShardBytes: 490}, {Name: "udp6", ShardBytes: 1394}}}
	var pacer Pacer
	out, err := pacer.ScheduleInto(nil, p, time.Now(), 1, make([]byte, 1300), func(string) int { return 1 })
	if err != nil || len(out) != 1 || out[0].Path != "udp6" {
		t.Fatal("missed usable wide standby", err)
	}
	p.Paths = p.Paths[:1]
	p.M, p.Ceiling = 0, 2000
	pacer = Pacer{}
	out, err = pacer.Schedule(p, time.Now(), 2, make([]byte, MaxPayload))
	if err != nil || len(out) != 4 {
		t.Fatal("low-rate fragmentation failed", err)
	}
}
