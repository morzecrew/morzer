package ops

import (
	"context"
	"errors"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

const (
	// firstStartTail is how many lines of each service are shown, as many as
	// of a failed task.
	firstStartTail = 10

	// firstStartBytes and firstStartLine bound what the services wrote: it
	// is a glance at the end of a log, whatever a service puts on a line.
	firstStartBytes = 64 << 10
	firstStartLine  = 400

	// firstStartTimeout bounds the read, which the rollback waits for.
	firstStartTimeout = 15 * time.Second
)

// saidOnFirstStart shows the last lines the services wrote when failure ended
// a first start, and returns failure, its hint naming them (#947).
//
// Afterwards nothing may be left to read them from: the rollback takes the
// services down (downFirstStart), and with them the logs an engine keeps, and
// `morzer logs` needs an installed release, which a first update that failed
// leaves none of. The lines are a warning and not part of the error, which the
// journal keeps and a notification sends off the machine.
func (d *Deps) saidOnFirstStart(ctx context.Context, st *engine.State, failure error) error {
	first, _ := st.Get(keyFirstStart)
	// An operator who stops it is asking for no log.
	if failure == nil || first != true || errors.Is(ctx.Err(), context.Canceled) {
		return failure
	}
	// The step's own time may be what ran out.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firstStartTimeout)
	defer cancel()

	said, err := d.lastSaid(ctx, st)
	switch {
	case err != nil:
		// The start's failure is the news; this is only what goes with it.
		logging.FromContext(ctx).Warn("cannot read what the services wrote", "error", err)
		return failure
	case said == "":
		return failure
	}
	st.Warn("the last lines the services wrote:\n%s", said)
	return domain.AsError(failure).WithHint("the warning with the services' last lines says why")
}

// lastSaid is the last lines of the services that are not running, or of every
// one where all are, scrubbed as `morzer logs` scrubs them. Empty where they
// wrote nothing, or where their secret values could not be read to scrub.
func (d *Deps) lastSaid(ctx context.Context, st *engine.State) (string, error) {
	cfg, err := engine.GetTyped[ports.RuntimeConfig](st, engine.KeyRuntimeConfig)
	if err != nil {
		return "", err
	}
	states, err := d.Runtime.Status(ctx, cfg)
	if err != nil || len(states) == 0 {
		return "", err
	}
	var down []string
	for _, s := range states {
		if !s.Running() && (s.State != "exited" || s.ExitCode != 0) {
			down = append(down, s.Name)
		}
	}
	stream, err := d.streamLogs(ctx, cfg, LogsOptions{Services: down, Tail: firstStartTail, Redact: true})
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()
	if !stream.RedactionArmed {
		return "", nil
	}
	text, err := io.ReadAll(io.LimitReader(stream, firstStartBytes))
	if err != nil {
		return "", err
	}
	return printable(string(text)), nil
}

// colour is a terminal's escape sequence, which a service may write.
var colour = regexp.MustCompile("\x1b\\[[0-9;?]*[ -/]*[@-~]")

// printable is text indented, without what would act on a terminal, blank
// lines, or the rest of a line past firstStartLine.
func printable(text string) string {
	var out []string
	for line := range strings.Lines(colour.ReplaceAllString(text, "")) {
		line = strings.TrimSpace(strings.Map(func(r rune) rune {
			switch {
			case r == '\t':
				return ' '
			case unicode.IsControl(r):
				return -1
			}
			return r
		}, line))
		if line == "" {
			continue
		}
		if runes := []rune(line); len(runes) > firstStartLine {
			line = string(runes[:firstStartLine]) + "…"
		}
		out = append(out, "  "+line)
	}
	return strings.Join(out, "\n")
}
