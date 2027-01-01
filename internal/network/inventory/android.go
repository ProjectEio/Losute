package inventory

import (
	"encoding/json"
	"errors"
)

// FromAndroid decodes local LinkProperties, independent of the WebView.
// No Java context or JNI pointer is retained by the networking package.
func FromAndroid(data []byte) (Inventory, error) {
	var inv Inventory
	if len(data) > 64<<10 || json.Unmarshal(data, &inv) != nil || inv.Links == nil {
		return Inventory{}, errors.New("cannot read Android network inventory")
	}
	inv.supplementRoutes(routeSource)
	return inv, nil
}
