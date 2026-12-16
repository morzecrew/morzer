//go:build windows

package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	unicodeutf16 "unicode/utf16"
)

// The task folder every spike task goes in, as decision 7's
// \Morzer\<installation>\.
const taskFolder = `\Morzer\spike-installation\`

// taskXML renders a task as decision 7 describes: SYSTEM, highest run level,
// no StartWhenAvailable (decision 28), the trigger given.
func taskXML(trigger, command, args string) string {
	esc := func(s string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <Triggers>` + trigger + `</Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>S-1-5-18</UserId>
      <RunLevel>HighestAvailable</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>false</StartWhenAvailable>
    <ExecutionTimeLimit>PT1H</ExecutionTimeLimit>
    <Enabled>true</Enabled>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>` + esc(command) + `</Command>
      <Arguments>` + esc(args) + `</Arguments>
    </Exec>
  </Actions>
</Task>
`
}

const (
	bootTrigger    = `<BootTrigger><Enabled>true</Enabled></BootTrigger>`
	farTimeTrigger = `<TimeTrigger><StartBoundary>2030-01-01T00:00:00</StartBoundary><Enabled>true</Enabled></TimeTrigger>`
)

// createTask registers name in taskFolder with schtasks /Create /XML. The
// file is UTF-16LE with a BOM, as Export-ScheduledTask writes one.
func createTask(dir, name, xmlText string) error {
	units := unicodeutf16.Encode([]rune(xmlText))
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xFE})
	_ = binary.Write(&b, binary.LittleEndian, units)
	path := filepath.Join(dir, name+".xml")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		return err
	}
	out, err := run("schtasks.exe", "/Create", "/TN", taskFolder+name, "/XML", path, "/F")
	if err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

func runTask(name string) error {
	out, err := run("schtasks.exe", "/Run", "/TN", taskFolder+name)
	if err != nil {
		return fmt.Errorf("%v: %s", err, out)
	}
	return nil
}

func endTask(name string) {
	_, _ = run("schtasks.exe", "/End", "/TN", taskFolder+name)
}

func queryTaskXML(name string) (string, error) {
	out, err := run("schtasks.exe", "/Query", "/TN", taskFolder+name, "/XML")
	// schtasks may write the XML as UTF-16; drop the zero bytes so it reads.
	return strings.ReplaceAll(out, "\x00", ""), err
}

// taskStates reads every task's state in taskFolder as decision 25 does: the
// number Get-ScheduledTask gives, through Windows PowerShell's ConvertTo-Json.
// raw is what PowerShell printed, so the output shows the number is a number.
func taskStates() (states map[string]int, raw string, err error) {
	raw, err = powershell(`Get-ScheduledTask -TaskPath '` + taskFolder + `' | Select-Object TaskName,State | ConvertTo-Json -Compress`)
	if err != nil {
		return nil, raw, err
	}
	type row struct {
		TaskName string
		State    json.RawMessage
	}
	var rows []row
	trimmed := strings.TrimSpace(raw)
	if strings.HasPrefix(trimmed, "{") {
		var one row
		err = json.Unmarshal([]byte(trimmed), &one)
		rows = []row{one}
	} else {
		err = json.Unmarshal([]byte(trimmed), &rows)
	}
	if err != nil {
		return nil, raw, err
	}
	states = map[string]int{}
	for _, r := range rows {
		var n int
		if err := json.Unmarshal(r.State, &n); err != nil {
			return nil, raw, fmt.Errorf("state of %s is not a number: %s", r.TaskName, r.State)
		}
		states[r.TaskName] = n
	}
	return states, raw, nil
}

// lastResult is a task's LastTaskResult, read as a number too.
func lastResult(name string) (int, string, error) {
	raw, err := powershell(`(Get-ScheduledTaskInfo -TaskPath '` + taskFolder + `' -TaskName '` + name + `').LastTaskResult | ConvertTo-Json`)
	if err != nil {
		return 0, raw, err
	}
	var n int
	err = json.Unmarshal([]byte(strings.TrimSpace(raw)), &n)
	return n, raw, err
}
