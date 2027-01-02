package direct

import (
	"fmt"
	"testing"
	"time"

	"losute/internal/direct/directory"
)

// Removing the first two volunteers must leave the rest connected
// over existing ICE links, even before any new checks can complete.
func independentLinks(sessions []*Session) (int, bool) {
	seen := map[string]bool{sessions[0].id: true}
	next := []*Session{sessions[0]}
	links := 0
	for len(next) > 0 {
		s := next[0]
		next = next[1:]
		s.mu.Lock()
		for _, n := range sessions {
			p := s.peers[n.id]
			if p == nil || p.Plan.Primary == "" {
				continue
			}
			links++
			if !seen[n.id] {
				next = append(next, n)
				seen[n.id] = true
			}
		}
		s.mu.Unlock()
	}
	return links, len(seen) == len(sessions)
}

func TestSimultaneousVolunteerDeparture(t *testing.T) {
	rooms, _, photos := newScaleRoom(t, 16)
	survivors := rooms[2:]
	var links int
	waitFor(t, func() bool {
		var ok bool
		links, ok = independentLinks(survivors)
		return ok
	})
	if links >= len(survivors)*7 {
		t.Fatalf("too many reserve links: %d", links)
	}
	addresses := make(map[string]string)
	for _, s := range survivors {
		addresses[s.id] = s.Status().LAN.IP
	}
	start := time.Now()
	rooms[0].cancel()
	rooms[1].cancel()
	rooms[0].Close()
	rooms[1].Close()
	waitFullRoom(t, survivors, photos)
	for _, s := range survivors {
		v := s.Status()
		if v.LAN.IP != addresses[v.ID] || v.Code != "" || v.PublicSignal != "" {
			t.Fatalf("unrequested invitation or IP change on %s", v.Name)
		}
	}
	// Rotate senders across the admission order so every trial crosses
	// different branches of the post-withdrawal routing table.
	rounds := min(32, len(survivors))
	var first time.Duration
	for i := range rounds {
		sender := survivors[len(survivors)-1-i*len(survivors)/rounds]
		text := fmt.Sprintf("after departure %d", i)
		if err := sender.SendMessage("", text); err != nil {
			t.Fatal(i, err)
		}
		checkBroadcast(t, survivors, i, sender.opts.Name, text)
		if i == 0 {
			first = time.Since(start)
		}
	}
	t.Logf("%d members, both volunteers left, %d existing directed links among survivors, stable IPs and first broadcast in %v, %d distinct senders", len(rooms), links, first, rounds)
}

func checkBroadcast(t *testing.T, room []*Session, round int, from, text string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for _, s := range room {
		for {
			s.mu.Lock()
			count := len(s.messages)
			name := s.opts.Name
			var last Message
			if count != 0 {
				last = s.messages[count-1]
			}
			s.mu.Unlock()
			if count == round+1 && last.Text == text && last.From == from {
				break
			}
			if count > round || time.Now().After(deadline) {
				t.Fatalf("broadcast %d from %s to %s: count=%d, last=%+v", round, from, name, count, last)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// Test every pair of losses in an ideal room of mutually compatible and
// willing peers. ICE reachability is tested separately using OS sockets.
func TestAnyTwoVolunteersLeave(t *testing.T) {
	var ids [maxMembers]string
	for i := range ids {
		ids[i] = fmt.Sprintf("%016x", i)
	}
	var links [maxMembers][]int
	var participating [maxMembers][maxMembers]bool
	for i, id := range ids {
		s := &Session{id: id, book: directory.New(id, nil), networkState: networkState{networks: allTransports},
			peers: make(map[string]*peer, maxMembers-1)}
		// Groups share the same order to exercise admission ties.
		for j, other := range ids {
			if i == j {
				continue
			}
			s.peers[other] = &peer{order: uint64(1 + j/4), networks: allTransports, PeerView: PeerView{ID: other, OnDemand: true}}
		}
		s.connectRoom(directory.Record{Order: uint64(1 + i/4)})
		for j, other := range ids {
			if i == j || s.peers[other].OnDemand || participating[i][j] {
				continue
			}
			participating[i][j], participating[j][i] = true, true
			links[i], links[j] = append(links[i], j), append(links[j], i)
		}
	}

	edges, peak, diameterBound, cases := 0, 0, 0, 0
	for _, adjacent := range links {
		edges += len(adjacent)
		peak = max(peak, len(adjacent))
	}
	if edges > 6*maxMembers || peak > 40 {
		t.Fatalf("excess links: total=%d peak=%d", edges, peak)
	}
	for a := range maxMembers {
		for b := a + 1; b < maxMembers; b++ {
			var seen [maxMembers]bool
			var queue, depth [maxMembers]int
			seen[a], seen[b] = true, true
			for seen[queue[0]] {
				queue[0]++
			}
			seen[queue[0]] = true
			count := 1
			for head := 0; head < count; head++ {
				node := queue[head]
				for _, other := range links[node] {
					if seen[other] {
						continue
					}
					seen[other] = true
					depth[other] = depth[node] + 1
					diameterBound = max(diameterBound, 2*depth[other])
					queue[count] = other
					count++
				}
			}
			if count != maxMembers-2 {
				t.Fatalf("loss of %d and %d left only %d members connected", a, b, count)
			}
			cases++
		}
	}
	t.Logf("%d double departures, %d directed ICE links, peak %d per member, surviving diameter <= %d hops", cases, edges, peak, diameterBound)
}
