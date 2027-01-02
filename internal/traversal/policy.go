package traversal

func needsPairedRetry(local, remote Offer) bool {
	if local.Mode == MultiExit || remote.Mode == MultiExit {
		return true
	}
	return local.Mode == Variable && remote.Mode == Variable && (local.Delta == 0 || remote.Delta == 0)
}

type UDPStrategy uint8

const (
	UDPSkip UDPStrategy = iota
	UDPEndpoint
	UDPBirthdayScan
	UDPBirthdaySpray
	UDPSeqDiagAsc
	UDPSeqDiagDesc
	UDPFallbackBoth
)

func ChooseUDP(local, remote Offer, localSmaller bool) UDPStrategy {
	if !local.Valid() || !remote.Valid() {
		return UDPSkip
	}
	if needsPairedRetry(local, remote) || local.Mode == Stable && remote.Mode == Stable {
		return UDPEndpoint
	}
	if local.Mode == Stable {
		return UDPBirthdayScan
	}
	if remote.Mode == Stable {
		return UDPBirthdaySpray
	}
	if local.Mode == Variable && remote.Mode == Variable {
		if localSmaller {
			return UDPSeqDiagAsc
		}
		return UDPSeqDiagDesc
	}
	if local.Mode == Variable && remote.Mode == Unknown {
		return UDPBirthdaySpray
	}
	if local.Mode == Unknown && remote.Mode == Variable {
		return UDPBirthdayScan
	}
	return UDPFallbackBoth
}

type TCPStrategy uint8

const (
	TCPDirect TCPStrategy = iota
	TCPRetryEndpoint
	TCPScan
	TCPSpray
	TCPSeqDiagAsc
	TCPSeqDiagDesc
	TCPDirectThenScan
	TCPDirectThenSpray
	TCPFallbackBoth
)

func ChooseTCP(local, remote Offer, localSmaller bool) TCPStrategy {
	if !local.Valid() || !remote.Valid() {
		return TCPDirect
	}
	if needsPairedRetry(local, remote) {
		return TCPRetryEndpoint
	}
	if local.Mode == Stable && remote.Mode == Stable {
		return TCPDirect
	}
	if local.Mode == Stable && remote.Mode == Variable {
		return TCPScan
	}
	if local.Mode == Variable && remote.Mode == Stable {
		return TCPSpray
	}
	if local.Mode == Variable && remote.Mode == Variable {
		if localSmaller {
			return TCPSeqDiagAsc
		}
		return TCPSeqDiagDesc
	}
	if local.Mode == Stable || remote.Mode == Variable {
		return TCPDirectThenScan
	}
	if local.Mode == Variable || remote.Mode == Stable {
		return TCPDirectThenSpray
	}
	return TCPFallbackBoth
}

func (m Mode) String() string {
	switch m {
	case Stable:
		return "stable"
	case Variable:
		return "variable"
	case MultiExit:
		return "multi-exit"
	default:
		return "unknown"
	}
}

func (s UDPStrategy) String() string {
	switch s {
	case UDPEndpoint:
		return "endpoint"
	case UDPBirthdayScan:
		return "birthday-scan"
	case UDPBirthdaySpray:
		return "birthday-spray"
	case UDPSeqDiagAsc:
		return "seq-asc"
	case UDPSeqDiagDesc:
		return "seq-desc"
	case UDPFallbackBoth:
		return "fallback-both"
	default:
		return "skip"
	}
}

func (s TCPStrategy) String() string {
	switch s {
	case TCPDirect:
		return "direct"
	case TCPRetryEndpoint:
		return "retry-endpoint"
	case TCPScan:
		return "scan"
	case TCPSpray:
		return "spray"
	case TCPSeqDiagAsc:
		return "seq-asc"
	case TCPSeqDiagDesc:
		return "seq-desc"
	case TCPDirectThenScan:
		return "direct-then-scan"
	case TCPDirectThenSpray:
		return "direct-then-spray"
	default:
		return "fallback-both"
	}
}
