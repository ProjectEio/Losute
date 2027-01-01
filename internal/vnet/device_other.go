//go:build !windows

package vnet

import (
	"context"
	"errors"
)

var errUnsupported = errors.New("仅 Windows 支持 Wintun")

func OccupiedSubnets() (Subnets, error) { return Subnets{}, errUnsupported }

func Open(context.Context, Endpoint, int) (Device, error) { return nil, errUnsupported }
