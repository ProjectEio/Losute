package vnet

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

type adapter struct {
	handle   *wintun.Adapter
	ring     wintun.Session
	readable *readWait
}

// Pin the unmodified release DLL in the executable directory during load.
// Keep the share mode read-only until Windows has mapped the verified file.
func verifyDLL() (*os.File, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(filepath.Dir(exe), "wintun.dll")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, fmt.Errorf("请将发布包内的 wintun.dll 和程序解压到同一目录 · %w", err)
	}
	file := os.NewFile(uintptr(handle), path)
	// SHA-256 of each DLL from the verified Wintun 0.14.1 archive.
	want := map[string]string{
		"amd64": "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce",
		"arm64": "f7ba89005544be9d85231a9e0d5f23b2d15b3311667e2dad0debd344918a3f80",
		"386":   "d694fa46ab4cfebcb2632d094c7aa97278eef2f8052438621766d863ae98a931",
		"arm":   "daad267411ecdc70a0535e274d2c3e9da3d0084bdac7662cb8424dd4a031b4d9",
	}[runtime.GOARCH]
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, 1<<20)); err != nil || fmt.Sprintf("%x", hash.Sum(nil)) != want {
		file.Close()
		return nil, errors.New("wintun.dll 校验失败，请重新解压完整发布包")
	}
	return file, nil
}

func Open(ctx context.Context, e Endpoint, mtu int) (Device, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		return nil, errors.New("请以管理员身份启动 Losute")
	}
	dll, err := verifyDLL()
	if err != nil {
		return nil, err
	}
	defer dll.Close()
	return openAdapter(ctx, e, mtu)
}

func OccupiedSubnets() (Subnets, error) {
	var blocked Subnets
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return blocked, err
	}
	for i := range routes {
		blocked.exclude(routes[i].DestinationPrefix.Prefix())
	}
	return blocked, nil
}

// Check again after admission. Another interface may have come up while
// the invitation was being opened.
func openAdapter(ctx context.Context, e Endpoint, mtu int) (Device, error) {
	blocked, err := OccupiedSubnets()
	if err != nil {
		return nil, err
	}
	if conflict := blocked[e.IP[2]]; conflict.IsValid() {
		return nil, fmt.Errorf("虚拟网段和已有路由 %s 冲突", conflict)
	}
	handle, err := wintun.CreateAdapter("Losute-"+e.Prefix().Masked().Addr().String(), "Wintun", nil)
	if err != nil {
		return nil, fmt.Errorf("无法创建 Wintun 网卡 · %w", err)
	}
	ring, err := handle.StartSession(1 << 20)
	if err != nil {
		_ = handle.Close()
		return nil, err
	}
	wait, err := newReadWait(ctx, ring.ReadWaitEvent())
	if err != nil {
		ring.End()
		_ = handle.Close()
		return nil, err
	}
	d := &adapter{handle, ring, wait}
	if err = d.configure(e, mtu); err != nil {
		d.Close()
		return nil, err
	}
	return d, nil
}

func (d *adapter) configure(e Endpoint, mtu int) error {
	luid := winipcfg.LUID(d.handle.LUID())
	iface, err := luid.IPInterface(windows.AF_INET)
	if err != nil {
		return err
	}
	iface.NLMTU = uint32(mtu)
	iface.ForwardingEnabled = false
	iface.DadTransmits = 0 // The room, not ARP, assigns unique addresses.
	if err = iface.Set(); err != nil {
		return err
	}
	return luid.AddIPAddress(e.Prefix())
}

// Keep the same adapter and ring when concurrent invitations resolve
// a slot conflict. Only this interface's private IPv4 lease changes.
func (d *adapter) SetIP(ip [4]byte) error {
	luid := winipcfg.LUID(d.handle.LUID())
	return luid.SetIPAddressesForFamily(windows.AF_INET, []netip.Prefix{(Endpoint{IP: ip}).Prefix()})
}

func (d *adapter) Read(buf []byte) (int, error) {
	packet, err := d.ring.ReceivePacket()
	if errors.Is(err, windows.ERROR_NO_MORE_ITEMS) {
		return 0, d.readable.wait()
	}
	if err != nil {
		return 0, err
	}
	defer d.ring.ReleaseReceivePacket(packet)
	if len(packet) > len(buf) {
		return 0, nil
	}
	return copy(buf, packet), nil
}

func (d *adapter) Write(b []byte) error {
	packet, err := d.ring.AllocateSendPacket(len(b))
	if err != nil {
		return err
	}
	copy(packet, b)
	d.ring.SendPacket(packet)
	return nil
}

func (d *adapter) Close() {
	d.readable.close()
	d.ring.End()
	_ = d.handle.Close()
}

// One event belongs to Wintun, the other to the room. A quiet interface
// can sleep indefinitely and still wake immediately on leave.
type readWait struct {
	events [2]windows.Handle
	stop   func() bool
	done   chan struct{}
}

func newReadWait(ctx context.Context, ready windows.Handle) (*readWait, error) {
	canceled, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	w := &readWait{events: [2]windows.Handle{canceled, ready}, done: make(chan struct{})}
	w.stop = context.AfterFunc(ctx, func() {
		_ = windows.SetEvent(canceled)
		close(w.done)
	})
	return w, nil
}

func (w *readWait) wait() error {
	index, err := windows.WaitForMultipleObjects(w.events[:], false, windows.INFINITE)
	if err != nil {
		return err
	}
	if index == windows.WAIT_OBJECT_0 {
		return context.Canceled
	}
	return nil
}

func (w *readWait) close() {
	// The cancellation callback may still be inside SetEvent.
	if !w.stop() {
		<-w.done
	}
	_ = windows.CloseHandle(w.events[0])
}
