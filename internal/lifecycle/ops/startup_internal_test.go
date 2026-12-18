package ops

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// Task Scheduler starts no task again after a failed exit, so a start at boot
// on Windows tries again itself, 30 seconds after each failure, until one
// succeeds, ends needing a human, or is interrupted (RFC 0079 p4#3).
func TestAStartAtBootTriesAgainUntilItSucceedsNeedsAHumanOrIsInterrupted(t *testing.T) {
	failed := domain.RuntimeError(errors.New("no engine"), "the engine does not answer yet")
	for name, tc := range map[string]struct {
		attempts []error // what each attempt ends with, the last repeated
		sleep    error
		runs     int
		code     int
		says     string
	}{
		"succeeds on the third": {attempts: []error{failed, failed, nil}, runs: 3, code: 0},
		"needs a human":         {attempts: []error{failed, domain.ManualIntervention(nil, "held")}, runs: 2, code: domain.ExitManualIntervention},
		"interrupted":           {attempts: []error{failed, domain.Interrupted("interrupted")}, runs: 2, code: domain.ExitInterrupted},
		"interrupted waiting": {attempts: []error{failed}, sleep: context.Canceled, runs: 1, code: domain.ExitInterrupted,
			says: "interrupted waiting"},
		"out of time waiting": {attempts: []error{failed}, sleep: context.DeadlineExceeded, runs: 1, code: domain.ExitInterrupted,
			says: "timed out waiting"},
	} {
		t.Run(name, func(t *testing.T) {
			var waits []time.Duration
			d := &Deps{Platform: "windows", Sleep: func(_ context.Context, wait time.Duration) error {
				waits = append(waits, wait)
				return tc.sleep
			}}
			runs := 0
			_, err := retryStartup(context.Background(), d, func() (Result, error) {
				runs++
				return Result{}, tc.attempts[min(runs, len(tc.attempts))-1]
			})
			assert.Equal(t, tc.code, domain.ExitCode(err), "%v", err)
			if tc.says != "" {
				assert.Contains(t, err.Error(), tc.says)
			}
			assert.Equal(t, tc.runs, runs)
			// A wait after each failure but the last, or the interrupted one.
			assert.Len(t, waits, max(tc.runs-1, 0)+map[bool]int{true: 1}[tc.sleep != nil])
			for _, w := range waits {
				assert.Equal(t, 30*time.Second, w)
			}
		})
	}
}

// Windows keeps a Mac's record of an exit 12 at boot, and an operator's run
// that succeeds removes it; Linux leaves both to systemd.
func TestAnExitTwelveAtBootIsRecordedOnWindowsAndAMac(t *testing.T) {
	for _, platform := range []string{"windows", "darwin", "linux"} {
		t.Run(platform, func(t *testing.T) {
			d := &Deps{Platform: platform, Paths: domain.PathsUnder(t.TempDir(), "demo")}
			require.NoError(t, os.MkdirAll(d.Paths.ManagerDir(), 0o700))
			d.recordStartup(Options{Startup: true}, domain.ManualIntervention(nil, "cannot take the containers down"))
			reason, held := d.startupHeld()
			assert.Equal(t, platform != "linux", held, reason)

			d.recordStartup(Options{}, nil)
			_, held = d.startupHeld()
			assert.False(t, held)
		})
	}
}

// A scheduled run on Windows asks no engine, so it stamps as it begins, but
// not one interrupted before it began.
func TestAScheduledRunOnWindowsInterruptedBeforeItBeganStampsNothing(t *testing.T) {
	d := &Deps{Platform: "windows", Paths: domain.PathsUnder(t.TempDir(), "demo")}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := d.scheduledRun(ctx, domain.StampBackup, false)
	assert.Equal(t, domain.ExitInterrupted, domain.ExitCode(err), "%v", err)
	assert.NoFileExists(t, d.Paths.StampFile(domain.StampBackup))
}
