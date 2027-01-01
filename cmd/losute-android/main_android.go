// Losute's Android entry point. The JVM owns the Activity and foreground
// service. A single Go dashboard survives WebView and Activity recreation.
package main

/*
#include <stdint.h>
#include <stdlib.h>
char *network_links(void);
int prepare_network(int vpn);
int establish_vpn(int subnet, int slot, int mtu);
void release_network(void);
void finish_app(void);
void notify_peer(const uint16_t *title, int title_len, const uint16_t *body, int body_len);
*/
import "C"

import (
	"context"
	"errors"
	"sync"
	"unicode/utf16"
	"unsafe"

	"losute/internal/app"
	"losute/internal/direct"
	"losute/internal/network/inventory"
	"losute/internal/vnet"
)

var (
	mu      sync.Mutex
	current *app.Dashboard
)

//export isPublicInvitation
func isPublicInvitation(code *C.char) C.int {
	_, err := direct.ParseInvitation(C.GoString(code), false)
	if err != nil {
		return 0
	}
	return 1
}

//export startDashboard
func startDashboard(dir *C.char, deviceName *C.uint16_t, length C.int) *C.char {
	mu.Lock()
	defer mu.Unlock()
	if current != nil {
		current.CheckUpdates()
		return C.CString(current.URL())
	}
	name := string(utf16.Decode(unsafe.Slice((*uint16)(unsafe.Pointer(deviceName)), length)))
	d, err := app.Start(context.Background(), C.GoString(dir), name, &app.Mobile{
		NetworkSource: networkSource,
		Prepare:       prepare,
		OpenVPN: func(ctx context.Context, ep vnet.Endpoint, mtu int) (vnet.Device, error) {
			return vnet.OpenTunnel(ctx, ep, mtu, func(ip [4]byte, mtu int) int {
				return int(C.establish_vpn(C.int(ip[2]), C.int(ip[3]), C.int(mtu)))
			})
		},
		Release: func() { C.release_network() },
		Notify:  notifyPeer,
	})
	if err != nil {
		return nil
	}
	current = d
	d.CheckUpdates()
	go func() {
		_ = d.Wait()
		mu.Lock()
		current = nil
		mu.Unlock()
		C.finish_app()
	}()
	return C.CString(d.URL())
}

// JNI strings use UTF-16. Pass the code units directly, including surrogate
// pairs in device names and nicknames. NewString copies both slices.
func notifyPeer(title, body string) {
	t := utf16.Encode([]rune(title))
	b := utf16.Encode([]rune(body))
	C.notify_peer((*C.uint16_t)(unsafe.Pointer(unsafe.SliceData(t))), C.int(len(t)),
		(*C.uint16_t)(unsafe.Pointer(unsafe.SliceData(b))), C.int(len(b)))
}

func networkSource() (inventory.Inventory, error) {
	data := C.network_links()
	if data == nil {
		return inventory.Inventory{}, errors.New("无法读取 Android 网络状态")
	}
	defer C.free(unsafe.Pointer(data))
	return inventory.FromAndroid([]byte(C.GoString(data)))
}

func prepare(vpn bool) error {
	var mode C.int
	if vpn {
		mode = 1
	}
	switch C.prepare_network(mode) {
	case 0:
		return nil
	case 1:
		return errors.New("未授权网络隧道，可切换到反向代理")
	case 2:
		return errors.New("请回到 Losute 重新连接")
	default:
		return errors.New("无法启动 Android 前台服务，请检查系统权限")
	}
}

func dashboard() *app.Dashboard {
	mu.Lock()
	defer mu.Unlock()
	return current
}

//export disconnectNetwork
func disconnectNetwork() {
	if d := dashboard(); d != nil {
		go d.Disconnect()
	}
}

//export notifyNetworkChanged
func notifyNetworkChanged() {
	if d := dashboard(); d != nil {
		d.NetworkChanged()
	}
}

func main() {}
