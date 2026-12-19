package nativehost

import (
	"bufio"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// OutputTailLines is how many of a run's last lines Output keeps, and
// LineLimit how much of each.
const (
	OutputTailLines = 20
	LineLimit       = 4096
)

// ReadOutput is a run's result read from the files its two streams went to,
// scrubbed by redact as the runner scrubs what it captures: each stream's head
// up to the runner's bound, and the last non-blank lines of both as Output.
func ReadOutput(stdout, stderr string, redact []string) ports.ExitResult {
	var out ports.ExitResult
	var outTail, errTail []string
	var cut bool
	out.Stdout, outTail, cut = ReadStream(stdout, redact)
	out.Truncated = cut
	out.Stderr, errTail, cut = ReadStream(stderr, redact)
	out.Truncated = out.Truncated || cut
	tail := append(outTail, errTail...)
	if len(tail) > OutputTailLines {
		tail = tail[len(tail)-OutputTailLines:]
	}
	out.Output = exec.Redact(redact, strings.Join(tail, "\n"))
	return out
}

// ReadStream is a run's stream as written, scrubbed by redact: its head kept
// up to the runner's bound, and its last non-blank lines, each kept to
// LineLimit bytes, so a stream of any size is read in bounded memory. What a
// bound cuts is scrubbed as cut, so no part of a value it split is kept, and
// the lines are scrubbed together, so a value of several lines is matched
// whole.
func ReadStream(path string, redact []string) (text string, tail []string, truncated bool) {
	f, err := os.Open(path) //nolint:gosec // a file of the run's own, under the installation's log directory
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = f.Close() }()
	var head, line strings.Builder
	lineCut := false
	rd := bufio.NewReader(f)
	for {
		frag, err := rd.ReadSlice('\n')
		if room := exec.DefaultMaxCapture - head.Len(); room < len(frag) {
			truncated = true
			head.Write(frag[:max(room, 0)])
		} else {
			head.Write(frag)
		}
		if room := LineLimit - line.Len(); room >= len(frag) {
			line.Write(frag)
		} else {
			line.Write(frag[:max(room, 0)])
			lineCut = true
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		s := strings.TrimRight(line.String(), "\r\n")
		if lineCut {
			s = exec.TrimCut(redact, s)
		}
		lineCut = false
		if strings.TrimSpace(s) != "" {
			tail = append(tail, s)
			if len(tail) > OutputTailLines {
				tail = tail[1:]
			}
		}
		line.Reset()
		if err != nil {
			truncated = truncated || !errors.Is(err, io.EOF)
			break
		}
	}
	if len(tail) > 0 {
		tail = strings.Split(exec.Redact(redact, strings.Join(tail, "\n")), "\n")
	}
	text = strings.TrimSuffix(head.String(), "\n")
	if truncated {
		return exec.RedactCut(redact, text), tail, truncated
	}
	return exec.Redact(redact, text), tail, truncated
}

func cannotRead(err error, path string) error { return domain.Internal(err, "cannot read %s", path) }
