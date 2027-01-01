//go:build windows

package tcpopen

import (
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	winDivertLayerNetwork     = 0
	winDivertShutdownBoth     = 3
	winDivertParamQueueLength = 0
	winDivertParamQueueTime   = 1
	winDivertParamQueueSize   = 2
	invalidHandleValue        = ^uintptr(0)

	wdFlagOutbound    uint32 = 1 << 17
	wdFlagIPv6        uint32 = 1 << 20
	wdFlagIPChecksum  uint32 = 1 << 21
	wdFlagTCPChecksum uint32 = 1 << 22
)

// winDivertAddress matches WinDivert 2.2 WINDIVERT_ADDRESS (80 bytes).
type winDivertAddress struct {
	Timestamp int64
	FlagsBits uint32
	Reserved2 uint32
	Data      [64]byte
}

type winDivertLib struct {
	dll          *syscall.LazyDLL
	procOpen     *syscall.LazyProc
	procRecv     *syscall.LazyProc
	procSend     *syscall.LazyProc
	procSetParam *syscall.LazyProc
	procShutdown *syscall.LazyProc
	procClose    *syscall.LazyProc
}

var (
	wdOnce sync.Once
	wdLib  *winDivertLib
)

func loadWinDivert() *winDivertLib {
	wdOnce.Do(func() {
		var candidates []string
		if env := os.Getenv("WINDIVERT_DIR"); env != "" {
			candidates = append(candidates, env)
		}
		if exe, err := os.Executable(); err == nil {
			exeDir := filepath.Dir(exe)
			candidates = append(candidates, exeDir, filepath.Join(exeDir, "third_party", "windivert", "x64"))
		}
		if cwd, err := os.Getwd(); err == nil {
			candidates = append(candidates, cwd, filepath.Join(cwd, "bin"), filepath.Join(cwd, "third_party", "windivert", "x64"))
		}
		for _, dir := range candidates {
			dllPath := filepath.Join(dir, "WinDivert.dll")
			st, err := os.Stat(dllPath)
			if err != nil || st.IsDir() {
				continue
			}
			dll := syscall.NewLazyDLL(dllPath)
			if dll.Load() != nil {
				continue
			}
			wdLib = &winDivertLib{
				dll:          dll,
				procOpen:     dll.NewProc("WinDivertOpen"),
				procRecv:     dll.NewProc("WinDivertRecv"),
				procSend:     dll.NewProc("WinDivertSend"),
				procSetParam: dll.NewProc("WinDivertSetParam"),
				procShutdown: dll.NewProc("WinDivertShutdown"),
				procClose:    dll.NewProc("WinDivertClose"),
			}
			return
		}
	})
	return wdLib
}

// punchShield uses WinDivert during an active TCP hole punch to:
//  1. Drop inbound middlebox TCP RSTs from peerIP so Windows SYN_SENT stays
//     alive for RFC 793 Simultaneous Open instead of aborting on first RST.
//  2. Drop outbound OS-generated TCP RSTs to peerIP so local NAT pinholes are
//     not torn down during listen/dial races.
//  3. Inject crafted low-TTL raw TCP SYNs directly onto the wire for zero-socket
//     NAT pinhole pre-heating and high-speed Cone scanning.
type punchShield struct {
	lib       *winDivertLib
	handle    uintptr
	localPort uint16
	closed    atomic.Bool
	closeOnce sync.Once
	wg        sync.WaitGroup
}

func openPunchShield(peerIP netip.Addr, localPort uint16) *punchShield {
	peerIP = peerIP.Unmap()
	if !peerIP.IsValid() || !peerIP.IsGlobalUnicast() || peerIP.IsPrivate() || peerIP.IsLoopback() {
		return nil
	}
	lib := loadWinDivert()
	if lib == nil {
		return nil
	}
	var filter string
	if peerIP.Is4() {
		ip := peerIP.String()
		filter = fmt.Sprintf(
			"tcp and ((inbound and ip.SrcAddr == %s and tcp.Rst) or (outbound and ip.DstAddr == %s and tcp.Rst))",
			ip, ip,
		)
	} else {
		ip := peerIP.String()
		filter = fmt.Sprintf(
			"tcp and ((inbound and ipv6.SrcAddr == %s and tcp.Rst) or (outbound and ipv6.DstAddr == %s and tcp.Rst))",
			ip, ip,
		)
	}
	fltBytes, err := syscall.BytePtrFromString(filter)
	if err != nil {
		return nil
	}
	r1, _, _ := lib.procOpen.Call(
		uintptr(unsafe.Pointer(fltBytes)),
		uintptr(winDivertLayerNetwork),
		0,
		0,
	)
	if r1 == 0 || r1 == invalidHandleValue {
		return nil
	}
	_, _, _ = lib.procSetParam.Call(r1, winDivertParamQueueLength, 2048)
	_, _, _ = lib.procSetParam.Call(r1, winDivertParamQueueSize, 2*1024*1024)
	_, _, _ = lib.procSetParam.Call(r1, winDivertParamQueueTime, 1000)

	s := &punchShield{lib: lib, handle: r1, localPort: localPort}
	s.wg.Add(1)
	go s.loop()
	return s
}

func (s *punchShield) loop() {
	defer s.wg.Done()
	var buf [4096]byte
	for {
		var recvLen uint32
		var addr winDivertAddress
		r1, _, _ := s.lib.procRecv.Call(
			s.handle,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(len(buf)),
			uintptr(unsafe.Pointer(&recvLen)),
			uintptr(unsafe.Pointer(&addr)),
		)
		if r1 == 0 {
			return
		}
		pkt := buf[:recvLen]
		if src, dst, flags, ok := parseTCPPacket(pkt); ok && flags&tcpFlagRST != 0 {
			if s.localPort == 0 || src.Port() == s.localPort || dst.Port() == s.localPort {
				continue // Suppress middlebox/OS RST for the active punch socket(s).
			}
		}
		var sentLen uint32
		_, _, _ = s.lib.procSend.Call(
			s.handle,
			uintptr(unsafe.Pointer(&pkt[0])),
			uintptr(len(pkt)),
			uintptr(unsafe.Pointer(&sentLen)),
			uintptr(unsafe.Pointer(&addr)),
		)
	}
}

func (s *punchShield) InjectSYN(src, dst netip.AddrPort, ttl uint8) bool {
	if s == nil || s.closed.Load() {
		return false
	}
	pkt := buildTCPSYN(src, dst, ttl, rand.Uint32())
	if len(pkt) == 0 {
		return false
	}
	addr := winDivertAddress{
		FlagsBits: wdFlagOutbound | wdFlagIPChecksum | wdFlagTCPChecksum,
	}
	if dst.Addr().Unmap().Is6() {
		addr.FlagsBits |= wdFlagIPv6
	}
	// IfIdx/SubIfIdx remain 0; Windows routes outbound WinDivert injections
	// via its normal routing table.
	var sentLen uint32
	r1, _, _ := s.lib.procSend.Call(
		s.handle,
		uintptr(unsafe.Pointer(&pkt[0])),
		uintptr(len(pkt)),
		uintptr(unsafe.Pointer(&sentLen)),
		uintptr(unsafe.Pointer(&addr)),
	)
	return r1 != 0
}

func (s *punchShield) Close() {
	if s == nil {
		return
	}
	s.closeOnce.Do(func() {
		s.closed.Store(true)
		_, _, _ = s.lib.procShutdown.Call(s.handle, winDivertShutdownBoth)
		s.wg.Wait()
		_, _, _ = s.lib.procClose.Call(s.handle)
	})
}
