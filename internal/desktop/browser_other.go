//go:build !windows

package desktop

import (
	"context"
	"errors"
)

// The transport and simulator packages also run on non-Windows test hosts.
var errPlatform = errors.New("桌面应用需要 Windows")

func SetAutoStart(bool) error                         { return errPlatform }
func Claim() (func(), bool, error)                    { return nil, false, errPlatform }
func Run(context.Context, string, string, bool) error { return errPlatform }
func Alert(error)                                     {}
func Notify(string, string)                           {}
func Avatar() []byte                                  { return nil }
func DisplayName() string                             { return "" }
func UseSystemProxy()                                 {}
