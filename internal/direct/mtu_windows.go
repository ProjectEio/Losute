package direct

import (
	"errors"

	"golang.org/x/sys/windows"
)

func setDontFragment(fd uintptr, ipv6 bool) bool {
	level, opt := windows.IPPROTO_IP, windows.IP_MTU_DISCOVER
	if ipv6 {
		level, opt = windows.IPPROTO_IPV6, windows.IPV6_MTU_DISCOVER
	}
	return windows.SetsockoptInt(windows.Handle(fd), level, opt, windows.IP_PMTUDISC_DO) == nil
}

func messageTooLarge(err error) bool { return errors.Is(err, windows.WSAEMSGSIZE) }
