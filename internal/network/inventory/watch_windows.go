package inventory

import (
	"context"

	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// Watch notifies onChange when local unicast addresses or default routes change.
// It blocks until ctx is canceled and unregisters OS callbacks before returning.
func Watch(ctx context.Context, onChange func()) {
	if onChange == nil || ctx.Err() != nil {
		return
	}
	addrCB, addrErr := winipcfg.RegisterUnicastAddressChangeCallback(func(kind winipcfg.MibNotificationType, row *winipcfg.MibUnicastIPAddressRow) {
		if kind == winipcfg.MibInitialNotification || row == nil {
			return
		}
		if row.Address.Addr().Unmap().IsGlobalUnicast() {
			onChange()
		}
	})
	routeCB, routeErr := winipcfg.RegisterRouteChangeCallback(func(kind winipcfg.MibNotificationType, row *winipcfg.MibIPforwardRow2) {
		if kind == winipcfg.MibInitialNotification || row == nil || row.Loopback {
			return
		}
		if p := row.DestinationPrefix.Prefix(); p.IsValid() && p.Bits() == 0 {
			onChange()
		}
	})
	if addrErr != nil && routeErr != nil {
		return
	}
	defer func() {
		if addrErr == nil {
			_ = addrCB.Unregister()
		}
		if routeErr == nil {
			_ = routeCB.Unregister()
		}
	}()
	<-ctx.Done()
}
