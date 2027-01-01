//go:build !windows

package inventory

func system() (Inventory, error) {
	inv, err := interfaces()
	// Connected UDP lookups are hints when route enumeration is unavailable.
	// A negative lookup is insufficient to disable STUN on another interface.
	inv.supplementRoutes(routeSource)
	if len(inv.Links) > 0 {
		err = nil
	}
	return inv, err
}
