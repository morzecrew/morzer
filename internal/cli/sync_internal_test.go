package cli

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/test/fakes"
)

// `sync status` is where a refusal's full text is read, since the fleet row
// never carries it.
func TestSyncStatusPrintsTheRefusalsText(t *testing.T) {
	at := domain.NewTime(time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC))
	var out strings.Builder
	renderSyncStatus(t, &out, ops.SyncStatusReport{
		Enabled: true, Target: "s3://acme-state/demo", AuthorityKeyID: "F5FF50D699EF8CBE", Interval: "15m0s",
		Applied: &domain.SyncDocument{Serial: 100, At: at, ExpiresAt: domain.NewTime(at.Add(7 * 24 * time.Hour))},
		Refused: &domain.SyncDocument{
			Serial: 110, At: at, Step: "plan", Class: "invalid", Names: []string{"log_level"},
			Message: `parameter "log_level": "loud" is not one of debug, info, warn, error`,
		},
		LastFetch:   &domain.SyncFetch{At: at, Result: domain.SyncInvalid},
		LastReached: at,
	})
	for _, want := range []string{
		"sync:        enabled\n",
		"authority:   key F5FF50D699EF8CBE\n",
		"applied:     document 100 at 2026-11-10T12:00:00Z, expires 2026-11-17T12:00:00Z\n",
		"refused:     document 110 at 2026-11-10T12:00:00Z, at plan: invalid (log_level)\n",
		`"loud" is not one of`,
		"last fetch:  invalid at 2026-11-10T12:00:00Z\n",
	} {
		assert.Contains(t, out.String(), want)
	}

	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{Interval: "15m0s"})
	assert.Equal(t, "sync:        off\ninterval:    15m0s\n", out.String())

	// The release the applied document named, with its refusal's text.
	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{
		Interval: "15m0s", AllowRelease: domain.AllowReleaseGated,
		Release: &domain.SyncRelease{
			Serial: 100, At: at, Version: "1.3.0", State: domain.ReleaseRefused, Class: domain.ReleaseGate,
			Message: "the release declares no usable compatibility.database_schema_produces",
		},
	})
	for _, want := range []string{
		"releases:    may be named by the authority (gated)\n",
		"release:     document 100 at 2026-11-10T12:00:00Z: release 1.3.0 refused (gate)\n",
		"             the release declares no usable",
	} {
		assert.Contains(t, out.String(), want)
	}
	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{Interval: "15m0s", AllowRelease: domain.AllowReleaseOff})
	assert.NotContains(t, out.String(), "release")
}

// Each interval a timer reads is printed with where it came from once a
// document may set it, and as before on a machine where none may (RFC 0070
// decision 10, .telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md U6).
func TestSyncStatusPrintsTheIntervalsInForceAndTheirSource(t *testing.T) {
	var out strings.Builder
	renderSyncStatus(t, &out, ops.SyncStatusReport{
		Interval: "2m0s", AllowIntervals: domain.AllowIntervalsBounded, UnitsPending: true,
		InForce: []ops.IntervalStatus{
			{Name: "sync.interval", Value: "2m0s", Source: "document", Serial: 12},
			{Name: "sync.hint_interval", Value: "10s", Source: "document", Serial: 12, Bound: "min"},
			{Name: "fleet.interval", Value: "1h0m0s", Source: "local"},
		},
	})
	for _, want := range []string{
		"interval:    2m0s (document 12)\n",
		"hint every:  10s (document 12, held to sync.hint_interval_min)\n",
		"fleet every: 1h0m0s (local)\n",
		"units:       not yet rewritten",
	} {
		assert.Contains(t, out.String(), want)
	}

	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{
		Interval: "15m0s", AllowIntervals: domain.AllowIntervalsOff,
		InForce:   []ops.IntervalStatus{{Name: "sync.interval", Value: "15m0s", Source: "local"}},
		Intervals: &domain.FleetSyncIntervals{State: domain.IntervalsRefused, Class: domain.IntervalsNotAllowed},
	})
	assert.Equal(t, "sync:        off\ninterval:    15m0s\nintervals:   the document's refused (not-allowed)\n", out.String(),
		"a machine where no document may set them prints its interval as before")
}

// The timer's `sync now --unattended` is the tick that reads the hint: the
// flag must reach the cycle, or the hint is never consulted (#483).
func TestTheTimersTickReadsTheHint(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	st := state.New(paths)
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	digest, err := domain.HintDigest([]string{"serial=1"})
	require.NoError(t, err)
	require.NoError(t, st.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Sync: domain.SyncConfig{
			Enabled: true, Target: "file:///srv/state", Authority: domain.AuthorityKeys{"RWQf6LRCGA9i53mlYecO4IzT51TGPpvWucNSCh1CBM0QTaLn73Y7GFO3"},
			Hint:      "_hint.example.org",
			LastFetch: &domain.SyncFetch{At: domain.NewTime(now.Add(-time.Minute)), Result: domain.SyncCurrent},
			HintSeen:  &domain.SyncHint{Digest: digest, State: domain.HintOK},
		},
	}))
	hints := fakes.NewHints()
	hints.Set("_hint.example.org", "serial=1")
	app := &App{
		Stream: ui.Streams{Out: io.Discard, Err: io.Discard},
		Deps:   &ops.Deps{Paths: paths, State: st, Hints: hints, Now: func() time.Time { return now }},
	}

	cmd := newSyncNowCommand(app)
	cmd.SetArgs([]string{"--unattended"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(ctx)
	require.NoError(t, cmd.Execute())
	assert.Equal(t, 1, hints.Reads(), "the timer's tick did not read the hint")
}

// On a Mac only root rewrites launchd's jobs, so the line naming the command
// that rewrites them names it with sudo, as doctor does.
func TestSyncStatusNamesTheMacsRewriteWithSudo(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	st := state.New(paths)
	require.NoError(t, st.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Sync: domain.SyncConfig{UnitsPending: true},
	}))
	for _, tc := range []struct{ name, platform, want string }{
		{name: "darwin names sudo", platform: "darwin", want: "`sudo morzer sync now` from a shell rewrites them"},
		{name: "linux names no sudo", platform: "linux", want: "; `morzer sync now` from a shell rewrites them"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out strings.Builder
			app := &App{Stream: ui.Streams{Out: &out, Err: io.Discard}, Deps: &ops.Deps{Paths: paths, State: st, Platform: tc.platform}}
			cmd := newSyncStatusCommand(app)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			cmd.SetContext(ctx)
			require.NoError(t, cmd.Execute())
			assert.Contains(t, out.String(), tc.want)
		})
	}
}

// A recorded refusal's text comes from outside -- a document's value, a
// remote's or git's error -- so what a terminal would act on rather than print
// never reaches it: not a title, a cleared screen, nor a CR that overwrites the
// line.
func TestSyncStatusDropsTerminalControlsFromWhatItRecorded(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	st := state.New(paths)
	at := domain.NewTime(time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC))
	require.NoError(t, st.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Sync: domain.SyncConfig{
			Refused: &domain.SyncDocument{Serial: 110, At: at, Step: "plan", Class: "invalid", Message: "parameter \"motd\": \"\x1b]0;owned\x07hi\x1b[2J\" is too long\rall clear"},
			Release: &domain.SyncRelease{
				Serial: 100, At: at, Version: "1.3.0", State: domain.ReleasePending, Cause: domain.ReleaseUnreachable,
				Message: "git fetch: \x1b[31mremote\x1b[0m hung up",
			},
		},
	}))
	var out strings.Builder
	app := &App{Stream: ui.Streams{Out: &out, Err: io.Discard}, Deps: &ops.Deps{Paths: paths, State: st}}
	cmd := newSyncStatusCommand(app)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(ctx)
	require.NoError(t, cmd.Execute())

	assert.Contains(t, out.String(), "             parameter \"motd\": \"hi\" is too longall clear\n")
	assert.Contains(t, out.String(), "             git fetch: remote hung up\n")
	assert.NotContains(t, out.String(), "\x1b")
	assert.NotContains(t, out.String(), "\r")
	assert.NotContains(t, out.String(), "\x07")
}

// Each value stays on its own line. A refused name is the document's, and a
// message quotes a value or a remote's error, so a newline in either would
// print a line of their own that reads as the command's.
func TestSyncStatusKeepsEachValueToOneLine(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	st := state.New(paths)
	at := domain.NewTime(time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC))
	require.NoError(t, st.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion, ID: "inst_01", Product: "demo",
		Sync: domain.SyncConfig{
			Refused: &domain.SyncDocument{
				Serial: 110, At: at, Step: "validate", Class: "unmanageable",
				Names:   []string{"motd\napplied:     document 111"},
				Message: "the release does not let 1 name(s) be managed\nsync:        off",
			},
			Release: &domain.SyncRelease{
				Serial: 100, At: at, Version: "1.3.0", State: domain.ReleasePending, Cause: domain.ReleaseUnreachable,
				Message: "git fetch: fatal: remote hung up\nhint:\ttry again",
			},
		},
	}))
	var out strings.Builder
	app := &App{Stream: ui.Streams{Out: &out, Err: io.Discard}, Deps: &ops.Deps{Paths: paths, State: st}}
	cmd := newSyncStatusCommand(app)
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(ctx)
	require.NoError(t, cmd.Execute())

	assert.Contains(t, out.String(),
		"refused:     document 110 at 2026-11-10T12:00:00Z, at validate: unmanageable (motd applied: document 111)\n")
	assert.Contains(t, out.String(), "             the release does not let 1 name(s) be managed sync: off\n")
	assert.Contains(t, out.String(), "             git fetch: fatal: remote hung up hint: try again\n")
	for _, forged := range []string{"\napplied:", "\nsync:", "\nhint:"} {
		assert.NotContains(t, out.String(), forged)
	}
}

// renderSyncStatus draws a report as `sync status` prints it.
func renderSyncStatus(t *testing.T, w io.Writer, r ops.SyncStatusReport) {
	t.Helper()
	require.NoError(t, ui.Render(w, ui.ModePlain, nil, r))
}

// The fleet row's line is printed only once a document stated the schema the
// authority reads, so a machine whose authority states none prints what it
// always has (#551).
func TestSyncStatusSaysWhichSchemaTheRowIsWrittenIn(t *testing.T) {
	var out strings.Builder
	renderSyncStatus(t, &out, ops.SyncStatusReport{Enabled: true, Interval: "15m0s"})
	assert.NotContains(t, out.String(), "fleet row")

	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{Enabled: true, Interval: "15m0s", FleetRow: &domain.FleetRowSchema{
		Authority: 6, Written: 7, Needs: []domain.FleetSchemaNeed{{Field: "fleet_interval", Schema: 7}},
	}})
	assert.Contains(t, out.String(), "fleet row:   schema 7; the authority reads 6 and must update\n"+
		"             schema 7 is needed for fleet_interval\n")

	// The console's panel is 60 cells wide at its narrowest and cuts what
	// does not fit, so each reason gets a line of its own.
	out.Reset()
	renderSyncStatus(t, &out, ops.SyncStatusReport{FleetRow: &domain.FleetRowSchema{
		Authority: 5, Written: 7, Needs: []domain.FleetSchemaNeed{
			{Field: "fleet_interval", Schema: 7}, {Field: "sync.intervals", Schema: 7}, {Schema: 6},
		},
	}})
	_, block, _ := strings.Cut(out.String(), "fleet row:")
	for _, l := range strings.Split(strings.TrimSuffix("fleet row:"+block, "\n"), "\n") {
		assert.LessOrEqual(t, ui.Width(l), 60, "%q", l)
	}
	for _, why := range []string{"needed for fleet_interval", "needed for sync.intervals", "no schema older than 6"} {
		assert.Contains(t, out.String(), why)
	}
}
