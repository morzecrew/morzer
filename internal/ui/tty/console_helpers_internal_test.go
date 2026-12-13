package tty

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/uitest"
	_ "github.com/morzecrew/morzer/internal/ui/views" // the registered views the panes draw with
)

// The console's model, driven by its messages with no terminal and no timer.
// Reads are started by the model and counted there, so what these assert
// about in-flight reads holds without any read running.

var consoleClock = time.Date(2026, 12, 3, 12, 31, 8, 0, time.UTC)

func fakeReads() ConsoleReads {
	return ConsoleReads{
		Inventory: func(context.Context) ([]ops.InstallationEntry, error) { return nil, nil },
		Summary: func(_ context.Context, p string) (ops.Summary, error) {
			return ops.Summary{Product: p, InstallationID: "inst_" + p}, nil
		},
		Status: func(_ context.Context, p string) (ops.Status, error) {
			return ops.Status{Product: p, InstallationID: "inst_" + p}, nil
		},
		Releases: func(context.Context, string) ([]ops.ReleaseEntry, error) { return nil, nil },
		Backups:  func(context.Context, string) ([]ports.BackupRef, error) { return nil, nil },
		History:  func(context.Context, string) (ops.History, error) { return ops.History{}, nil },
		Logs:     func(context.Context, string, string) (string, error) { return "", nil },
		Doctor:   func(context.Context, string) (ops.DoctorReport, error) { return ops.DoctorReport{}, nil },
		Config:   func(context.Context, string) (ConsoleConfig, error) { return ConsoleConfig{}, nil },
		Sync:     func(context.Context, string) (ops.SyncStatusReport, error) { return ops.SyncStatusReport{}, nil },
	}
}

func newTestConsole(t *testing.T, width, height int, th *theme.Theme) *consoleModel {
	t.Helper()
	if th == nil {
		th = theme.New(false, true)
	}
	m := newConsoleModel(context.Background(), ConsoleOptions{Theme: th, Reads: fakeReads()})
	t.Cleanup(m.cancel)
	m.now = func() time.Time { return consoleClock }
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	return m
}

func entries(products ...string) []ops.InstallationEntry {
	out := make([]ops.InstallationEntry, len(products))
	for i, p := range products {
		out[i] = ops.InstallationEntry{Product: p}
	}
	return out
}

// listed starts the inventory read, as Init does, and lands its answer.
func listed(m *consoleModel, es []ops.InstallationEntry, err error) {
	m.readInventory()
	m.Update(inventoryMsg{slot: m.inventory.slot, entries: es, err: err, at: consoleClock})
}

// answer lands a read the model started for the selected installation.
func answer(m *consoleModel, kind panelKind, v any, err error) {
	k := panelKey{m.selected, kind}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, gen: m.gen, value: v, err: err, at: consoleClock})
}

// machine lands a read of every installation: their rows, their releases or
// their journals.
func machine[T any](m *consoleModel, kind panelKind, values map[string]T, errs map[string]error) {
	k := panelKey{"", kind}
	if errs == nil {
		errs = map[string]error{}
	}
	m.Update(panelMsg{slot: m.observation(k).slot, key: k, value: perInstallation[T]{values: values, errs: errs}, at: consoleClock})
}

func shown(m *consoleModel) string { return ansi.Strip(m.View().Content) }

// assertFits is the layout's own contract: every row exactly as wide as the
// terminal, so a long name or a wide rune never wraps and scrolls the screen.
func assertFits(t *testing.T, m *consoleModel) {
	t.Helper()
	lines := strings.Split(m.View().Content, "\n")
	assert.Len(t, lines, m.height)
	for i, line := range lines {
		assert.Equal(t, m.width, ui.Width(line), "row %d: %q", i, ansi.Strip(line))
	}
}

// previewText is the preview's lines as one line of text, so what it wraps
// reads as it was written.
func previewText(m *consoleModel) string {
	return strings.Join(strings.Fields(ansi.Strip(strings.Join(m.previewLines(m.previewWidth()), " "))), " ")
}

func at(d time.Duration) domain.Time { return domain.Time{Time: consoleClock.Add(-d)} }

// report is the named one of the CLI's golden reports.
func report[T any](t *testing.T, reports []uitest.Report, name string) T {
	t.Helper()
	for _, r := range reports {
		if r.Name == name {
			v, ok := r.Value.(T)
			require.True(t, ok, "report %q is a %T", name, r.Value)
			return v
		}
	}
	t.Fatalf("no report named %q", name)
	var zero T
	return zero
}
