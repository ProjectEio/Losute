package desktop

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Wintun requires the elevated desktop executable. Run only in the current
// user's interactive logon session, with no stored password or time limit.
func startupXML(sid, executable string) []byte {
	var path strings.Builder
	_ = xml.EscapeText(&path, []byte(executable))
	task := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers><LogonTrigger><UserId>` + sid + `</UserId></LogonTrigger></Triggers>
  <Principals><Principal id="User">
    <UserId>` + sid + `</UserId>
    <LogonType>InteractiveToken</LogonType>
    <RunLevel>HighestAvailable</RunLevel>
  </Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
  </Settings>
  <Actions Context="User"><Exec>
    <Command>` + path.String() + `</Command>
    <Arguments>--autostart</Arguments>
  </Exec></Actions>
</Task>`
	units := utf16.Encode([]rune("\ufeff" + task))
	data := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(data[2*i:], u)
	}
	return data
}

func SetAutoStart(enabled bool) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return err
	}
	sid := user.User.Sid.String()
	name := "Losute-" + sid
	if !enabled {
		return schedule("/Delete", "/TN", name, "/F")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	file, err := os.CreateTemp("", "losute-task-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(startupXML(sid, exe))
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return schedule("/Create", "/TN", name, "/XML", file.Name(), "/F")
}

func schedule(args ...string) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(system, "schtasks.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Run()
}
