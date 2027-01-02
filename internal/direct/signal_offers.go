package direct

import (
	"encoding/binary"
	"net/netip"

	"losute/internal/traversal"
	"losute/pkg/route"
)

// Peer revision 4 identifies independently authenticated channels per transport.
// Signaling servers forward opaque profiles and do not negotiate it.
const peerRevision byte = 4

func encodeHello(h hello) []byte {
	w := make(meshWriter, 0, 16+len(h.Name)+len(h.MAC)+len(h.RelayKey))
	w.str(h.Name)
	w.str(h.MAC)
	w = append(w, byte(h.Networks))
	w.blob(h.RelayKey)
	return append(w, peerRevision)
}

func decodeHello(raw []byte) (hello, bool) {
	r := meshReader{data: raw}
	var h hello
	h.Name = r.str(96)
	h.MAC = r.str(32)
	h.Networks = transports(r.byte())
	h.RelayKey = r.blob(64)
	if r.byte() != peerRevision || r.invalid || len(r.data) != 0 {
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
	w := make(meshWriter, 0, size)
	w.number(uint64(len(offers)))
	for name, o := range offers {
		w.str(name)
		w.number(uint64(o.Generation))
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
		w.str(o.User)
		w.str(o.Password)
		w.number(uint64(len(o.Candidates)))
		for _, c := range o.Candidates {
			w.str(c)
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
	r := meshReader{data: raw}
	n := r.count(maxPathEntries)
	if r.invalid {
		return nil, false
	}
	offers := make(map[string]offer, n)
	for range n {
		name := r.str(32)
		network := route.NetworkOf(name)
		switch network {
		case "udp4", "udp6", "tcp4", "tcp6":
		default:
			return nil, false
		}
		gen := r.number()
		flags := r.byte()
		if flags&^(offerComplete|offerPunch|offerOpenTCP) != 0 || gen > uint64(int(^uint(0)>>1)) ||
			flags&offerOpenTCP != 0 && network != "tcp4" && network != "tcp6" {
			return nil, false
		}
		user := r.str(256)
		pass := r.str(256)
		nc := r.count(maxCandidates)
		if r.invalid {
			return nil, false
		}
		cands := make([]string, nc)
		for i := range nc {
			cands[i] = r.str(1024)
		}
		if r.invalid {
			return nil, false
		}
		var punch traversal.Offer
		if flags&offerPunch != 0 {
			if len(r.data) < 9 {
				return nil, false
			}
			var ip4 [4]byte
			copy(ip4[:], r.data[:4])
			punch = traversal.Offer{
				Addr:  netip.AddrFrom4(ip4),
				Port:  binary.BigEndian.Uint16(r.data[4:6]),
				Mode:  traversal.Mode(r.data[6]),
				Delta: int16(binary.BigEndian.Uint16(r.data[7:9])),
			}
			r.data = r.data[9:]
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
	if len(r.data) != 0 {
		return nil, false
	}
	return offers, true
}
