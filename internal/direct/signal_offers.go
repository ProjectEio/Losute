package direct

import (
	"encoding/binary"
	"net/netip"

	"losute/internal/direct/wire"
	"losute/internal/traversal"
	"losute/pkg/route"
)

// Revision 6 carries invitation duty inside the encrypted member card.
// Signaling servers forward opaque profiles and do not negotiate it.
const peerRevision byte = 6

func encodeHello(h hello) []byte {
	w := make(wire.Encoder, 0, 16+len(h.Name)+len(h.MAC)+len(h.RelayKey))
	w.Text(h.Name)
	w.Text(h.MAC)
	w = append(w, byte(h.Networks))
	w.Blob(h.RelayKey)
	return append(w, peerRevision, h.Entry.State, h.Entry.Next)
}

func decodeHello(raw []byte) (hello, bool) {
	r := wire.NewDecoder(raw)
	var h hello
	h.Name = r.Text(96)
	h.MAC = r.Text(32)
	h.Networks = transports(r.Byte())
	h.RelayKey = r.Blob(64)
	if r.Byte() != peerRevision {
		return hello{}, false
	}
	h.Entry = entryRole{State: r.Byte(), Next: r.Byte()}
	if !r.Done() || h.Entry.State > serving || h.Entry.Next > maxMembers || h.Entry.Next != 0 && h.Entry.State != serving {
		return hello{}, false
	}
	return h, true
}

const (
	offerComplete byte = 1 << iota
	offerPunch
	offerOpenTCP
)

func encodeOffers(offers map[string]offer) []byte {
	size := 8
	for name, o := range offers {
		size += 33 + len(name) + len(o.User) + len(o.Password)
		for _, c := range o.Candidates {
			size += 2 + len(c)
		}
	}
	w := make(wire.Encoder, 0, size)
	w.Number(uint64(len(offers)))
	for name, o := range offers {
		w.Text(name)
		w.Number(uint64(o.Generation))
		var flags byte
		if o.Complete {
			flags |= offerComplete
		}
		if o.Punch.Valid() {
			flags |= offerPunch
		}
		if o.OpenTCP {
			flags |= offerOpenTCP
		}
		w = append(w, flags)
		w.Text(o.User)
		w.Text(o.Password)
		w.Number(uint64(len(o.Candidates)))
		for _, c := range o.Candidates {
			w.Text(c)
		}
		if flags&offerPunch != 0 {
			ip4 := o.Punch.Addr.As4()
			w = append(w, ip4[:]...)
			w = binary.BigEndian.AppendUint16(w, o.Punch.Port)
			w = append(w, byte(o.Punch.Mode))
			w = binary.BigEndian.AppendUint16(w, uint16(o.Punch.Delta))
		}
	}
	return w
}

func decodeOffers(raw []byte) (map[string]offer, bool) {
	r := wire.NewDecoder(raw)
	n := r.Count(maxPathEntries)
	if r.Failed() {
		return nil, false
	}
	offers := make(map[string]offer, n)
	for range n {
		name := r.Text(32)
		network, _ := route.ParseChannel(name)
		switch network {
		case "udp4", "udp6", "tcp4", "tcp6":
		default:
			return nil, false
		}
		gen := r.Number()
		flags := r.Byte()
		if flags&^(offerComplete|offerPunch|offerOpenTCP) != 0 || gen > uint64(int(^uint(0)>>1)) ||
			flags&offerOpenTCP != 0 && network != "tcp4" && network != "tcp6" {
			return nil, false
		}
		user := r.Text(256)
		pass := r.Text(256)
		nc := r.Count(maxCandidates)
		if r.Failed() {
			return nil, false
		}
		cands := make([]string, nc)
		for i := range nc {
			cands[i] = r.Text(maxCandidateBytes)
		}
		if r.Failed() {
			return nil, false
		}
		var punch traversal.Offer
		if flags&offerPunch != 0 {
			rawPunch := r.Take(9)
			if len(rawPunch) != 9 {
				return nil, false
			}
			var ip4 [4]byte
			copy(ip4[:], rawPunch[:4])
			punch = traversal.Offer{
				Addr:  netip.AddrFrom4(ip4),
				Port:  binary.BigEndian.Uint16(rawPunch[4:6]),
				Mode:  traversal.Mode(rawPunch[6]),
				Delta: int16(binary.BigEndian.Uint16(rawPunch[7:9])),
			}
			if !punch.Valid() {
				return nil, false
			}
		}
		if _, dup := offers[name]; dup {
			return nil, false
		}
		offers[name] = offer{
			Generation: int(gen),
			User:       user,
			Password:   pass,
			Candidates: cands,
			Complete:   flags&offerComplete != 0,
			OpenTCP:    flags&offerOpenTCP != 0,
			Punch:      punch,
		}
	}
	if !r.Done() {
		return nil, false
	}
	return offers, true
}
