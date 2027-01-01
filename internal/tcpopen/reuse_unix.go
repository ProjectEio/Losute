//go:build unix

package tcpopen

import (
	"syscall"

	"golang.org/x/sys/unix"
)

const refused = syscall.ECONNREFUSED

func setReuseAddr(fd uintptr) error {
	if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return err
	}
	if err := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1); err != nil && err != unix.ENOPROTOOPT {
		return err
	}
	return nil
}
