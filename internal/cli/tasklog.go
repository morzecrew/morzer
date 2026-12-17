package cli

import (
	"fmt"
	"os"
	"strings"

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
// them, since the streams it replaces are set up first. Only flags before a
// bare "--" count.
func taskLogPath(args []string) string {
	for i, arg := range args {
		switch {
		case arg == "--":
			return ""
		case arg == "--"+taskLogFlag && i+1 < len(args):
			return args[i+1]
		case strings.HasPrefix(arg, "--"+taskLogFlag+"="):
			return strings.TrimPrefix(arg, "--"+taskLogFlag+"=")
		}
	}
	return ""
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
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600) //nolint:gosec // the task's own log, named by the task
}
