package route

import "time"

// A draft reserves queue slots and time on a copy of the pacer. Failed
// admission leaves every transport free for the next datagram.
type draft struct {
	pending                          Pacer
	plan                             Plan
	now, admission, deadline         time.Time
	packets                          []Packet
	slots, pathSlots                 [maxPaths]int
	size, jitterLimit                float64
	spread, preferShort, split, mice bool
	sticky                           string
}

func (s *Pacer) schedule(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte, slots [maxPaths]int) ([]Packet, error) {
	var pathSlots [maxPaths]int
	for i := range p.Paths {
		pathSlots[i] = -1
	}
	return s.scheduleFor(batch, p, now, admission, seq, data, slots, pathSlots, false)
}

func (s *Pacer) scheduleFor(batch *Batch, p *Plan, now, admission time.Time, seq uint64, data []byte, slots, pathSlots [maxPaths]int, mice bool) ([]Packet, error) {
	sticky := s.stickyPathFor(p, now, mice)
	d := draft{
		pending: *s, plan: *p, slots: slots, pathSlots: pathSlots, now: now, admission: admission, deadline: now.Add(MaxQueue),
		size: float64(p.shardSize(len(data)) + FrameOverhead), jitterLimit: max(18, 1.5*p.Paths[0].Jitter),
		spread:      len(p.Paths) > 1 && p.frames() == 1 && p.Flow == 0,
		split:       p.K > 1 && len(data) > p.Paths[0].ShardLimit(),
		preferShort: p.Cautious && s.demand < .45*p.Paths[0].rate(),
		mice:        mice,
		sticky:      sticky,
	}
	if batch != nil {
		d.packets = batch[:0]
	} else {
		d.packets = make([]Packet, 0, p.frames())
	}
	d.prepare()
	for range p.K {
		if !d.reserve(nil, "", "", false) {
			return nil, ErrBusy
		}
	}
	avoid := ""
	if p.K == 1 && len(p.Paths) > 1 {
		avoid = d.packets[0].Path
	}
	for range p.M {
		if !d.reserve(nil, avoid, "", true) {
			break
		}
	}
	if err := p.encode(seq, data, d.packets); err != nil {
		return nil, err
	}
	if p.Duplicate {
		d.addCopies()
	}
	*s = d.pending
	return d.packets, nil
}

func (d *draft) prepare() {
	p, s := &d.plan, &d.pending
	if p.Ceiling == 0 {
		s.global = time.Time{}
	} else if p.Ceiling > s.lastCap && s.global.After(d.now) {
		// A higher allowance repays the outstanding byte debt faster.
		remaining := float64(s.global.Sub(d.now)) * s.lastCap / p.Ceiling
		s.global = d.now.Add(time.Duration(remaining))
	}
	s.lastCap = p.Ceiling
}

func (d *draft) addCopies() {
	p := &d.plan
	other := ""
	if p.K == 1 && p.M > 0 {
		if len(d.packets) < 2 {
			return
		}
		other = d.packets[1].Path
	}
	for _, pkt := range d.packets[:p.K] {
		d.reserve(pkt.Frame, pkt.Path, other, true)
	}
}

func (d *draft) reserve(frame []byte, avoid, other string, repair bool) bool {
	p := &d.plan
	best := d.selectWriter(avoid, other, repair)
	if best.path < 0 {
		return false
	}
	name := p.Paths[best.path].Name
	d.slots[best.path]--
	d.pathSlots[best.path] = best.slot
	d.pending.paths[best.slot] = reservation{name, best.end}
	if p.Ceiling > 0 {
		d.pending.global = best.start.Add(time.Duration(d.size / p.Ceiling * float64(time.Second)))
	}
	d.packets = append(d.packets, Packet{Path: name, Frame: frame, At: best.send, Deadline: d.deadline,
		Priority: d.mice && p.Flow != 0 && !repair && p.K == 1 && best.start.After(best.send)})
	return true
}
