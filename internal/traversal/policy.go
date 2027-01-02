package traversal

// A strategy is also the address-free name shown for the current phase.
type Strategy string

const (
	Endpoint Strategy = "endpoint"
	Scan     Strategy = "scan"
	Spray    Strategy = "spray"
	SeqAsc   Strategy = "seq-asc"
	SeqDesc  Strategy = "seq-desc"
)

// Plan is shared by UDP4 and TCP4. Both peers derive the same number of
// phases from the exchanged offers, with complementary roles in each phase.
func Plan(local, remote Offer, localSmaller bool) []Strategy {
	switch {
	case !local.Valid() || !remote.Valid():
		return nil
	case local.Mode == Single && remote.Mode == Single:
		// A single observation on both sides gives no evidence of direction.
		if localSmaller {
			return []Strategy{Endpoint, Scan, Spray}
		}
		return []Strategy{Endpoint, Spray, Scan}
	case local.Mode == MultiExit || remote.Mode == MultiExit:
		return []Strategy{Endpoint}
	case local.Mode == Variable && remote.Mode == Variable:
		if local.Delta == 0 || remote.Delta == 0 {
			return []Strategy{Endpoint}
		}
		if localSmaller {
			return []Strategy{SeqAsc}
		}
		return []Strategy{SeqDesc}
	case local.Mode == remote.Mode:
		return []Strategy{Endpoint}
	case local.Mode == Stable || remote.Mode == Variable:
		return []Strategy{Scan}
	default:
		return []Strategy{Spray}
	}
}

func (m Mode) String() string {
	switch m {
	case Stable:
		return "stable"
	case Variable:
		return "variable"
	case MultiExit:
		return "multi-exit"
	case Single:
		return "single"
	default:
		return ""
	}
}
