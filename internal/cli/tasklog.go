package cli

import (
	"bytes"
	"strings"
	"sync"

	"github.com/morzecrew/morzer/internal/infra/logging"
)

// taskLogFlag names the file a scheduled task's run writes its output to. Task
// Scheduler keeps no output of a task, and its action cannot set the variable
// that stamps a launchd job's lines, so the task passes this instead (RFC 0079
// p4#2). It is hidden: a person reads the output where they run the command.
const taskLogFlag = "task-log"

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
	f       *logging.Rotated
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
	f, err := logging.OpenRotated(l.path)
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
