package direct

import (
	"errors"

	"golang.org/x/sys/unix"
)

func setDontFragment(fd uintptr, ipv6 bool) bool {
	if ipv6 {
		return unix.SetsockoptInt(int(fd), unix.IPPROTO_IPV6, unix.IPV6_MTU_DISCOVER, unix.IPV6_PMTUDISC_PROBE) == nil
	}
	return unix.SetsockoptInt(int(fd), unix.IPPROTO_IP, unix.IP_MTU_DISCOVER, unix.IP_PMTUDISC_PROBE) == nil
}

func messageTooLarge(err error) bool { return errors.Is(err, unix.EMSGSIZE) }
