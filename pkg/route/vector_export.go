package route

import "math"

// A route to a downstream member can be much faster through another
// volunteer even while the direct ICE link still works. Price every
// additional hop, then prefer fewer hops and the lowest first slot on a
// tie. Additive costs give all destinations behind a branch the same
// best prefix. Rank the quantized weights that neighbors actually see.
const transitMargin = 24

func (l Leg) exportCost(hops int) float64 {
	return math.Round(l.Cost) + float64(hops-1)*transitMargin
}

// ExportThrough is the two-leg case used by the four-member simulator.
func (l Leg) ExportThrough(direct Leg) bool {
	return l.Cost > 0 && (direct.Cost == 0 || l.exportCost(2) < direct.exportCost(1))
}

type Export struct {
	tree, direct Tree
	checked      [LastSlot + 1]byte
	sources      [LastSlot + 1]*Tree
	first        [LastSlot + 1]byte
	depth        [LastSlot + 1]byte
	cost         [LastSlot + 1]float64
}

// Source records the current, validated tree of an eligible volunteer.
// Its edges can resolve a prefix conflict while several views converge.
func (e *Export) Source(slot byte, advertised *Tree) {
	e.sources[slot] = advertised
}
