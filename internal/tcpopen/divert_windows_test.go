//go:build windows

package tcpopen

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadWinDivertFromBinDir(t *testing.T) {
	binDir, err := filepath.Abs(filepath.Join("..", "..", "bin"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(binDir, "WinDivert.dll")); err != nil {
		t.Skip("bin/WinDivert.dll not staged")
	}
	t.Setenv("WINDIVERT_DIR", binDir)
	lib := loadWinDivert()
	if lib == nil {
		t.Fatalf("loadWinDivert returned nil with WINDIVERT_DIR=%s", binDir)
	}
	for name, proc := range map[string]any{
		"WinDivertOpen":     lib.procOpen,
		"WinDivertRecv":     lib.procRecv,
		"WinDivertSend":     lib.procSend,
		"WinDivertSetParam": lib.procSetParam,
		"WinDivertShutdown": lib.procShutdown,
		"WinDivertClose":    lib.procClose,
	} {
		if proc == nil {
			t.Fatalf("missing proc %s", name)
		}
	}
	if err := lib.procOpen.Find(); err != nil {
		t.Fatalf("WinDivertOpen not found in DLL: %v", err)
	}
	if err := lib.procSend.Find(); err != nil {
		t.Fatalf("WinDivertSend not found in DLL: %v", err)
	}
	if err := lib.procRecv.Find(); err != nil {
		t.Fatalf("WinDivertRecv not found in DLL: %v", err)
	}
	if err := lib.procSetParam.Find(); err != nil {
		t.Fatalf("WinDivertSetParam not found in DLL: %v", err)
	}
	if err := lib.procShutdown.Find(); err != nil {
		t.Fatalf("WinDivertShutdown not found in DLL: %v", err)
	}
	if err := lib.procClose.Find(); err != nil {
		t.Fatalf("WinDivertClose not found in DLL: %v", err)
	}
}
