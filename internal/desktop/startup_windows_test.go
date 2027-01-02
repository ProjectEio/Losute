package desktop

import (
	"encoding/binary"
	"encoding/xml"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestStartupTask(t *testing.T) {
	const exe = `C:\用户\A & B\Losute.exe`
	const sid = "S-1-5-21-42"
	data := startupXML(sid, exe)
	if len(data)%2 != 0 || binary.LittleEndian.Uint16(data) != 0xfeff {
		t.Fatal("expected UTF-16LE")
	}
	units := make([]uint16, len(data)/2-1)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(data[2*i+2:])
	}
	task := string(utf16.Decode(units))
	var fields struct {
		User    string `xml:"Principals>Principal>UserId"`
		Trigger string `xml:"Triggers>LogonTrigger>UserId"`
		Logon   string `xml:"Principals>Principal>LogonType"`
		Level   string `xml:"Principals>Principal>RunLevel"`
		Limit   string `xml:"Settings>ExecutionTimeLimit"`
		Command string `xml:"Actions>Exec>Command"`
		Args    string `xml:"Actions>Exec>Arguments"`
	}
	_, body, _ := strings.Cut(task, "?>")
	if err := xml.Unmarshal([]byte(body), &fields); err != nil {
		t.Fatal(err)
	}
	if fields.User != sid || fields.Trigger != sid || fields.Logon != "InteractiveToken" || fields.Level != "HighestAvailable" || fields.Command != exe || fields.Args != "--autostart" || fields.Limit != "PT0S" {
		t.Fatalf("unexpected task: %+v", fields)
	}
}
