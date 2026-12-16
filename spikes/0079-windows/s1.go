//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// s1 measures decision 8's self-update and decision 26's failed undo, with
// the binary held running by a SYSTEM scheduled task.
func s1(base string) {
	dir := filepath.Join(base, "s1")
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail("S1", "workdir: %v", err)
		return
	}
	self, _ := os.Executable()
	exe := filepath.Join(dir, "morzer.exe")
	old := exe + ".old"
	staged := filepath.Join(dir, "morzer.exe.staged")
	fresh := func() (oldHash, newHash string) {
		_ = os.Remove(exe)
		_ = os.Remove(old)
		_ = os.Remove(staged)
		if err := copyFile(self, exe, nil); err != nil {
			fail("S1", "copy: %v", err)
		}
		if err := copyFile(self, staged, []byte("\nNEW-RELEASE\n")); err != nil {
			fail("S1", "stage: %v", err)
		}
		return fileHash(exe), fileHash(staged)
	}

	oldHash, newHash := fresh()
	pid, ok := holdByTask(dir, "s1-hold", exe)
	if !ok {
		return
	}

	err := moveReplace(staged, exe)
	check(err != nil, "S1.1", "renaming over the running morzer.exe (MoveFileEx REPLACE_EXISTING) is refused: %s", errno(err))

	start := time.Now()
	err = moveNoReplace(exe, old)
	check(err == nil, "S1.2", "the running morzer.exe, started by a SYSTEM task, renames to morzer.exe.old: %s", errno(err))
	err = moveNoReplace(staged, exe)
	window := time.Since(start)
	check(err == nil, "S1.3", "the staged binary renames into morzer.exe: %s; no morzer.exe for %s", errno(err), window)
	got, runErr := run(exe, "hash")
	check(runErr == nil && got == newHash, "S1.3", "the new morzer.exe starts and is the staged one: hash %s, staged %s, old %s (%v)", got, newHash, oldHash, runErr)
	check(processAlive(pid), "S1.3", "the old process (pid %d) runs on from morzer.exe.old", pid)

	err = os.Remove(old)
	check(err != nil, "S1.4", "morzer.exe.old cannot be removed while the old process runs: %s", errno(err))
	endTask("s1-hold")
	exited := waitExit(pid, 20*time.Second)
	err = os.Remove(old)
	info("S1.4", "removing morzer.exe.old the moment its process has exited: %s", errno(err))
	if err != nil {
		tries, rerr := retry(50, 100*time.Millisecond, func() error { return os.Remove(old) })
		info("S1.4", "then with a bounded retry (50 x 100ms): %d attempts, %s", tries, errno(rerr))
		err = rerr
	}
	check(exited && err == nil, "S1.4", "once it exits, morzer.exe.old can be removed, as the next start does: exited %v, %s", exited, errno(err))

	// Decision 8's undo: the second rename fails, the first is put back.
	oldHash, _ = fresh()
	pid, ok = holdByTask(dir, "s1-hold", exe)
	if !ok {
		return
	}
	if err := moveNoReplace(exe, old); err != nil {
		fail("S1.5", "setup: rename aside: %s", errno(err))
		return
	}
	stagedHeld, herr := openShared(staged, "r")
	if herr != nil {
		fail("S1.5", "setup: hold the staged binary: %s", errno(herr))
	}
	err = moveNoReplace(staged, exe)
	check(err != nil, "S1.5", "with the staged binary held without FILE_SHARE_DELETE, the second rename fails: %s", errno(err))
	err = moveNoReplace(old, exe)
	got, runErr = run(exe, "hash")
	check(err == nil && got == oldHash && runErr == nil, "S1.5", "the undo puts the old binary back at its path, and it runs: undo %s, hash %s, old %s", errno(err), got, oldHash)
	if herr == nil {
		windows.CloseHandle(stagedHeld)
	}

	// Decision 26: the undo fails too when a scanner holds morzer.exe.old.
	if err := moveNoReplace(exe, old); err != nil {
		fail("S1.6", "setup: rename aside again: %s", errno(err))
		endTask("s1-hold")
		return
	}
	oldHeld, herr := openShared(old, "r")
	info("S1.6", "opening the running morzer.exe.old for read without FILE_SHARE_DELETE, as a scanner might: %s", errno(herr))
	stagedHeld, sherr := openShared(staged, "r")
	if sherr != nil {
		fail("S1.6", "setup: hold the staged binary: %s", errno(sherr))
	}
	err = moveNoReplace(staged, exe)
	info("S1.6", "second rename, staged held: %s", errno(err))
	if herr == nil {
		err = moveNoReplace(old, exe)
		check(isErrno(err, windows.ERROR_SHARING_VIOLATION) || isErrno(err, windows.ERROR_ACCESS_DENIED), "S1.6",
			"with morzer.exe.old held without FILE_SHARE_DELETE, the undo fails too, which decision 26 reports: %s", errno(err))
		_, statErr := os.Stat(exe)
		check(os.IsNotExist(statErr), "S1.6", "and there is then no morzer.exe, as decision 26 says: stat %v", statErr)
		go func() {
			time.Sleep(300 * time.Millisecond)
			windows.CloseHandle(oldHeld)
		}()
		tries, err := retry(20, 50*time.Millisecond, func() error { return moveNoReplace(old, exe) })
		check(err == nil, "S1.6", "a bounded retry (20 x 50ms) puts it back once the holder lets go after 300ms: %d attempts, %s", tries, errno(err))
	} else {
		unmeasured("S1.6", "morzer.exe.old could not be held without FILE_SHARE_DELETE while it runs, so a scanner cannot block the undo that way: %s", errno(herr))
	}
	if sherr == nil {
		windows.CloseHandle(stagedHeld)
	}
	endTask("s1-hold")
	waitExit(pid, 20*time.Second)
}

// holdByTask starts exe sleeping from a SYSTEM task, as a scheduled job
// holds morzer.exe running, and returns its pid.
func holdByTask(dir, name, exe string) (int, bool) {
	pidFile := filepath.Join(dir, name+".pid")
	_ = os.Remove(pidFile)
	if err := createTask(dir, name, taskXML(farTimeTrigger, exe, "sleep 600 "+pidFile)); err != nil {
		fail("S1", "register the holding task: %v", err)
		return 0, false
	}
	if err := runTask(name); err != nil {
		fail("S1", "run the holding task: %v", err)
		return 0, false
	}
	if err := waitFor(pidFile, 30*time.Second); err != nil {
		fail("S1", "the holding task did not start: %v", err)
		return 0, false
	}
	raw, _ := os.ReadFile(pidFile)
	pid := atoi(strings.TrimSpace(string(raw)))
	info("S1", "morzer.exe runs as pid %d from task %s%s", pid, taskFolder, name)
	return pid, true
}
