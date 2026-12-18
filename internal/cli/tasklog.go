package cli

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// taskLogFlag names the file a scheduled task's run writes its output to. Task
// Scheduler keeps no output of a task, and its action cannot set the variable
// that stamps a launchd job's lines, so the task passes this instead (RFC 0079
// p4#2). It is hidden: a person reads the output where they run the command.
const taskLogFlag = "task-log"

// taskLogLimit is the size past which a task's log is moved aside to .1 before
// the next run appends to it, and taskLogKept how many of those are kept.
const (
	taskLogLimit = 10 << 20
	taskLogKept  = 5
)

// taskLogPath is the value of --task-log in args, read before cobra parses
// them, since the streams it replaces are set up first: the last one given, as
// cobra reads it. Only flags before a bare "--" count.
func taskLogPath(args []string) string {
	path := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return path
		case arg == "--"+taskLogFlag && i+1 < len(args):
			i++ // the value, whatever it looks like, as cobra takes it
			path = args[i]
		case strings.HasPrefix(arg, "--"+taskLogFlag+"="):
			path = strings.TrimPrefix(arg, "--"+taskLogFlag+"=")
		}
	}
	return path
}

// taskLog is a run's output on its way to the task's log. The log is in the
// machine's tree, which is written only once the tree's guard passes (RFC 0079
// decision 2, row 69), so until then what the run writes is held, and a run
// that never passes the guard writes nothing there.
type taskLog struct {
	mu      sync.Mutex
	path    string
	held    bytes.Buffer
	f       *os.File
	written bool // opened or failed to: the guard passed
}

func (l *taskLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	switch {
	case l.f != nil:
		return l.f.Write(p)
	case l.written:
		// A log that cannot be opened leaves the output nowhere: the run
		// matters more than its log.
		return len(p), nil
	}
	return l.held.Write(p)
}

// open opens the log once the guard has passed, and writes what was held.
func (l *taskLog) open() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.written {
		return
	}
	l.written = true
	f, err := openTaskLog(l.path)
	if err != nil {
		return
	}
	l.f = f
	_, _ = l.f.Write(l.held.Bytes())
	l.held.Reset()
}

func (l *taskLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		_ = l.f.Close()
	}
}

// openTaskLog opens a task's log for appending, after moving it to .1, and
// each older one up, once it is past taskLogLimit; the oldest is dropped.
func openTaskLog(path string) (*os.File, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > taskLogLimit {
		for n := taskLogKept - 1; n >= 1; n-- {
			from := fmt.Sprintf("%s.%d", path, n)
			if _, err := os.Stat(from); err == nil {
				if err := atomicfs.Rename(from, fmt.Sprintf("%s.%d", path, n+1)); err != nil {
					return nil, err
				}
			}
		}
		if err := atomicfs.Rename(path, path+".1"); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // the task's own log, in a tree its guard passed
}
