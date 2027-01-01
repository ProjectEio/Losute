package desktop

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"image/png"
	"os"
	"testing"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

// Map resources only. Never execute the administrator application in a build.
func TestPackagedApp(t *testing.T) {
	path := os.Getenv("LOSUTE_VERIFY_APP")
	if path == "" {
		t.Skip("requires a packaged desktop executable")
	}
	exe, err := pe.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer exe.Close()
	header, ok := exe.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || exe.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || header.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatal("expected a native Windows amd64 GUI executable")
	}
	module, err := windows.LoadLibraryEx(path, 0, windows.LOAD_LIBRARY_AS_DATAFILE|windows.LOAD_LIBRARY_AS_IMAGE_RESOURCE)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.FreeLibrary(module)
	resource := func(name, kind windows.ResourceID) []byte {
		t.Helper()
		info, err := windows.FindResource(module, name, kind)
		if err != nil {
			t.Fatal(err)
		}
		data, err := windows.LoadResourceData(module, info)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	var manifest struct {
		Execution struct {
			Level    string `xml:"level,attr"`
			UIAccess string `xml:"uiAccess,attr"`
		} `xml:"trustInfo>security>requestedPrivileges>requestedExecutionLevel"`
	}
	b := resource(windows.CREATEPROCESS_MANIFEST_RESOURCE_ID, windows.RT_MANIFEST)
	if err := xml.Unmarshal(b, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Execution.Level != "requireAdministrator" || manifest.Execution.UIAccess != "false" {
		t.Fatal("wrong execution level", manifest.Execution)
	}
	group := resource(trayGroup, windows.RT_GROUP_ICON)
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	if len(group) != 6+14*len(sizes) || int(binary.LittleEndian.Uint16(group[4:])) != len(sizes) {
		t.Fatal("bad icon group")
	}
	for i, size := range sizes {
		id := binary.LittleEndian.Uint16(group[6+i*14+12:])
		raw := resource(windows.ResourceID(id), windows.RT_ICON)
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != size || cfg.Height != size {
			t.Fatalf("bad %d px icon: %v", size, err)
		}
	}
	icon := trayIcon(win.HINSTANCE(module))
	if icon == 0 {
		t.Fatal("the tray failed to load its embedded icon")
	}
	win.DestroyIcon(icon)
	t.Logf("amd64 GUI, %s, tray sizes %v", manifest.Execution.Level, sizes)
}
