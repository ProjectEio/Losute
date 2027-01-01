package tcpopen

import (
	"syscall"

	"golang.org/x/sys/windows"
)

const refused = windows.WSAECONNREFUSED

func setReuseAddr(fd uintptr) error {
	return syscall.SetsockoptInt(syscall.Handle(fd), syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
}
