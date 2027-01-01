//go:build !windows && !linux

package direct

import (
	"errors"
	"syscall"
)

func setDontFragment(uintptr, bool) bool { return false }
func messageTooLarge(err error) bool     { return errors.Is(err, syscall.EMSGSIZE) }
