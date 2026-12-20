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
// up to the runner's bound, and the last non-blank lines of both as Output:
// stdout's, then stderr's, since the files do not keep the order in which the
// process wrote to one and then the other (#833).
func ReadOutput(stdout, stderr string, redact []string) ports.ExitResult {
	var out ports.ExitResult
	var outTail, errTail []string
	var cut bool
	out.Stdout, outTail, cut = ReadStream(stdout, redact)
	out.Truncated = cut
	out.Stderr, errTail, cut = ReadStream(stderr, redact)
	out.Truncated = out.Truncated || cut
	// The tail the streams share is scrubbed whole before it is counted
	// down: a value of several lines one stream begins and the other ends
	// meets itself here, and every byte any value covers goes.
	joined, _ := io.ReadAll(exec.RedactReader(redact, strings.NewReader(strings.Join(append(outTail, errTail...), "\n"))))
	tail := strings.Split(string(joined), "\n")
	if len(tail) > OutputTailLines {
		tail = tail[len(tail)-OutputTailLines:]
	}
	out.Output = strings.Join(tail, "\n")
	return out
}

// ReadStream is a run's stream as written, scrubbed by redact: its head kept
// up to the runner's bound, and its last non-blank lines, each kept to
// LineLimit bytes, so a stream of any size is read in bounded memory. The
// stream is scrubbed as it is read, before a bound cuts it or its lines are
// kept, so no part of a value is.
func ReadStream(path string, redact []string) (text string, tail []string, truncated bool) {
	f, err := os.Open(path) //nolint:gosec // a file of the run's own, under the installation's log directory
	if err != nil {
		return "", nil, false
	}
	defer func() { _ = f.Close() }()
	var head, line strings.Builder
	rd := bufio.NewReader(exec.RedactReader(redact, f))
	for {
		frag, err := rd.ReadSlice('\n')
		if room := exec.DefaultMaxCapture - head.Len(); room < len(frag) {
			truncated = true
			head.Write(frag[:max(room, 0)])
		} else {
			head.Write(frag)
		}
		if room := LineLimit - line.Len(); room > 0 {
			line.Write(frag[:min(room, len(frag))])
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if s := strings.TrimRight(line.String(), "\r\n"); strings.TrimSpace(s) != "" {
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
	return strings.TrimSuffix(head.String(), "\n"), tail, truncated
}

func cannotRead(err error, path string) error { return domain.Internal(err, "cannot read %s", path) }
