//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// s5 measures decision 7's tasks: a boot task as SYSTEM, decision 25's
// numeric state, decision 28's one-at-a-time catch-up, decision 10's
// CTRL_BREAK to a console child of a task, and decision 24's sops lookup.
func s5(base string) {
	dir := filepath.Join(base, "s5")
	_ = os.RemoveAll(dir)
	bin := filepath.Join(dir, "bin")
	out := filepath.Join(dir, "out")
	for _, d := range []string{bin, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			fail("S5", "workdir: %v", err)
			return
		}
	}
	self, _ := os.Executable()
	morzer := filepath.Join(bin, "morzer.exe")
	_ = copyFile(self, morzer, nil)
	_ = copyFile(self, filepath.Join(bin, "sops.exe"), nil)

	// S5.1: the boot task, registered from XML and read back.
	lookOut := filepath.Join(out, "lookpath.txt")
	if err := createTask(dir, "boot", taskXML(bootTrigger, morzer, "lookpath "+lookOut)); err != nil {
		fail("S5.1", "register a boot-trigger task from XML: %v", err)
	} else {
		pass("S5.1", "schtasks /Create /XML registers a boot-trigger task as SYSTEM in %s", taskFolder)
		x, err := queryTaskXML("boot")
		if i, j := strings.Index(x, "<Triggers>"), strings.Index(x, "</Principals>"); i >= 0 && j > i {
			info("S5.1", "read back: %s", strings.Join(strings.Fields(x[i:j]), " "))
		} else {
			info("S5.1", "read back, %d bytes: %s", len(x), strings.Join(strings.Fields(x[:min(len(x), 900)]), " "))
		}
		check(err == nil && strings.Contains(x, "BootTrigger") && strings.Contains(x, "S-1-5-18") && strings.Contains(x, "HighestAvailable"), "S5.1",
			"schtasks /Query /XML reads back its boot trigger, SYSTEM and the highest run level: %v", err)
		check(err == nil && !strings.Contains(x, "<StartWhenAvailable>true"), "S5.1", "StartWhenAvailable stays off, as decision 28 asks")
		if err := runTask("boot"); err != nil {
			fail("S5.1", "run the boot task on demand: %v", err)
		} else if err := waitFor(lookOut, 30*time.Second); err != nil {
			fail("S5.1", "the boot task wrote nothing: %v", err)
		} else {
			time.Sleep(500 * time.Millisecond)
			f := facts(lookOut)
			check(f["user"] == sidSystem, "S5.1", "the task runs as SYSTEM: %s", f["user"])
			info("S5.5", "SYSTEM's PATH in the task: %s", f["path"])
			check(strings.HasPrefix(f["before"], "not found"), "S5.5", "with the PATH the task is given, sops.exe beside morzer.exe is not found: %s", f["before"])
			check(strings.EqualFold(f["after"], filepath.Join(bin, "sops.exe")), "S5.5", "with morzer.exe's directory first on PATH, it is: %s", f["after"])
			check(f["ran"] == "sops-probe", "S5.5", "and it runs: %s", f["ran"])
		}
	}
	unmeasured("S5.1", "that the boot trigger runs before anyone logs on: a hosted runner cannot reboot, so the task was started on demand")

	// S5.2 and S5.3: a backup and an update, one after the other.
	for name, secs := range map[string]int{"backup": 8, "update": 3} {
		if err := createTask(dir, name, taskXML(farTimeTrigger, morzer, fmt.Sprintf("job %s %d %s", name, secs, out))); err != nil {
			fail("S5.3", "register %s: %v", name, err)
			return
		}
	}
	states, raw, err := taskStates()
	info("S5.2", "Get-ScheduledTask | ConvertTo-Json, idle: %s %v", raw, errOrNil(err))
	check(err == nil && states["backup"] == 3, "S5.2", "an idle task's state reads as the number 3 (ready): %v", states)
	if err := runTask("backup"); err != nil {
		fail("S5.3", "run backup: %v", err)
		return
	}
	sawRunning := false
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		states, raw, err = taskStates()
		if err == nil && states["backup"] == 4 {
			sawRunning = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	info("S5.2", "while backup runs: %s %v", raw, errOrNil(err))
	check(sawRunning, "S5.2", "a running task's state reads as the number 4, as decision 25 reads it: %v", states)
	waited := 0
	deadline = time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		states, _, err = taskStates()
		if err == nil && states["backup"] != 4 {
			break
		}
		waited++
		time.Sleep(250 * time.Millisecond)
	}
	if err := runTask("update"); err != nil {
		fail("S5.3", "run update: %v", err)
		return
	}
	_ = waitFor(filepath.Join(out, "update.end"), 30*time.Second)
	time.Sleep(time.Second)
	bEnd, uStart := stamp(out, "backup.end"), stamp(out, "update.start")
	check(bEnd > 0 && uStart >= bEnd, "S5.3", "waiting on the state (%d polls), update started after backup ended: backup end %d, update start %d", waited, bEnd, uStart)
	for _, name := range []string{"backup", "update"} {
		n, raw, err := lastResult(name)
		check(err == nil && n == 0, "S5.3", "%s's LastTaskResult reads as the number 0: %s %v", name, raw, errOrNil(err))
	}

	// S5.4: CTRL_BREAK to a console child, from a task and from a console.
	breakTask := filepath.Join(out, "break-task.txt")
	if err := createTask(dir, "break", taskXML(farTimeTrigger, morzer, "breakparent "+breakTask)); err == nil && runTask("break") == nil {
		if err := waitFor(breakTask, 60*time.Second); err == nil {
			time.Sleep(500 * time.Millisecond)
			f := facts(breakTask)
			info("S5.4", "from a SYSTEM task: console window %s, GenerateConsoleCtrlEvent %s, child %s, exit %s", f["console"], f["generate"], f["child"], f["exit"])
			check(f["child"] == "got break", "S5.4", "a CTRL_BREAK reaches a console child of a task, in a process group of its own: %s", f["child"])
		} else {
			fail("S5.4", "the break task wrote nothing: %v", err)
		}
	} else {
		fail("S5.4", "register or run the break task")
	}
	breakDirect := filepath.Join(out, "break-direct.txt")
	if o, err := run(self, "breakparent", breakDirect); err != nil {
		info("S5.4", "direct: %v %s", err, o)
	}
	f := facts(breakDirect)
	info("S5.4", "from the job's own console: GenerateConsoleCtrlEvent %s, child %s, exit %s", f["generate"], f["child"], f["exit"])
}

func facts(path string) map[string]string {
	raw, _ := os.ReadFile(path)
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			out[k] = v
		}
	}
	return out
}

func stamp(dir, name string) int64 {
	raw, _ := os.ReadFile(filepath.Join(dir, name))
	n, _ := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	return n
}

// lookpathRole is what the boot task runs: find sops with the PATH it was
// given, then with its own directory first, as decision 24 does.
func lookpathRole(outFile string) {
	var lines []string
	// time and session date the run against the boot and any logon (QEMU run).
	var session uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	lines = append(lines, "time="+time.Now().UTC().Format(time.RFC3339Nano), fmt.Sprintf("session=%d", session))
	lines = append(lines, "user="+tokenUser(), "path="+os.Getenv("PATH"))
	if p, err := exec.LookPath("sops"); err != nil {
		lines = append(lines, "before=not found: "+err.Error())
	} else {
		lines = append(lines, "before="+p)
	}
	self, _ := os.Executable()
	_ = os.Setenv("PATH", filepath.Dir(self)+string(os.PathListSeparator)+os.Getenv("PATH"))
	p, err := exec.LookPath("sops")
	if err != nil {
		lines = append(lines, "after=not found: "+err.Error())
	} else {
		lines = append(lines, "after="+p)
		o, err := exec.Command("sops", "sops").CombinedOutput()
		lines = append(lines, "ran="+strings.TrimSpace(string(o))+errOrNil(err))
	}
	_ = os.WriteFile(outFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func jobRole(name string, secs int, dir string) {
	writeFile(filepath.Join(dir, name+".start"), strconv.FormatInt(time.Now().UnixNano(), 10))
	time.Sleep(time.Duration(secs) * time.Second)
	writeFile(filepath.Join(dir, name+".end"), strconv.FormatInt(time.Now().UnixNano(), 10))
}

var procGetConsoleWindow = windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow")

// breakParentRole starts a console child in a process group of its own and
// sends it CTRL_BREAK, as decision 10 cancels one.
func breakParentRole(outFile string) {
	var lines []string
	hwnd, _, _ := procGetConsoleWindow.Call()
	lines = append(lines, fmt.Sprintf("console=0x%x", hwnd))
	childFile := outFile + ".child"
	_ = os.Remove(childFile)
	self, _ := os.Executable()
	cmd := exec.Command(self, "breakchild", childFile)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		lines = append(lines, "start="+err.Error())
		_ = os.WriteFile(outFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
		return
	}
	_ = waitFor(childFile, 10*time.Second)
	err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid))
	lines = append(lines, "generate="+errno(err))
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		lines = append(lines, "exit="+errno(err))
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		lines = append(lines, "exit=still running after 10s, killed")
	}
	raw, _ := os.ReadFile(childFile)
	lines = append(lines, "child="+strings.TrimSpace(string(raw)))
	_ = os.WriteFile(outFile, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func breakChildRole(outFile string) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	writeFile(outFile, "ready")
	select {
	case <-c:
		writeFile(outFile, "got break")
	case <-time.After(30 * time.Second):
		writeFile(outFile, "no break within 30s")
		os.Exit(3)
	}
}
