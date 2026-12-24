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
		Drift:    func(context.Context, string) (ops.ConfigDiffReport, error) { return ops.ConfigDiffReport{}, nil },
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

// listed lands the machine's installations and, the first time, where there is one
// alone, opens it: most tests are of one installation's own places.
func listed(m *consoleModel, es []ops.InstallationEntry, err error) {
	first := m.inventory.value == nil
	inventoried(m, es, err)
	if first && err == nil && len(es) == 1 && m.selected == "" {
		m.selectProduct(es[0].Product)
	}
}

// inventoried starts the inventory read, as Init does, and lands its answer.
func inventoried(m *consoleModel, es []ops.InstallationEntry, err error) {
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

// typing is the screen with the terminal's cursor as ▏ before the cell it is on, and
// "" where it is hidden.
func typing(m *consoleModel) string {
	v := m.View()
	if v.Cursor == nil {
		return ""
	}
	lines := strings.Split(ansi.Strip(v.Content), "\n")
	l := lines[v.Cursor.Y]
	lines[v.Cursor.Y] = ansi.Cut(l, 0, v.Cursor.X) + "▏" + ansi.Cut(l, v.Cursor.X, ansi.StringWidth(l))
	return strings.Join(lines, "\n")
}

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

// previewText is the detail's state and its text as one line, so what it wraps
// reads as it was written.
func previewText(m *consoleModel) string {
	_, _, state, text := m.detailParts(m.textWidth())
	return strings.Join(strings.Fields(ansi.Strip(state+" "+strings.Join(text, " "))), " ")
}

// placeText is the places column's lines.
func placeText(m *consoleModel) []string {
	lines, _ := m.placeLines(m.height)
	return lines
}

// columnText is what a column draws, as text.
func columnText(m *consoleModel, p paneKind) string {
	lay := m.layout()
	var lines []string
	switch p {
	case paneTable:
		lines = m.listColumn(lay.list)
	case panePreview:
		if lay.detail.w > 0 {
			lines = m.drawDetail(lay.detail).lines
		}
	case paneRail:
		lines = placeText(m)
	}
	return stripped(strings.Join(lines, "\n"))
}

// rowAt is where the list draws its i-th row on the screen.
func rowAt(m *consoleModel, i int) (x, y int) {
	r := m.layout().list
	cols, _, _ := m.viewColumns()
	y = r.y + len(m.listTop(r)) + i
	if titled(cols) {
		y++
	}
	return r.x + 6, y
}

// buttonsOf are the detail's buttons, each its label and its key.
func buttonsOf(m *consoleModel) []string {
	var out []string
	for _, b := range m.buttons() {
		out = append(out, strings.TrimSpace(b.label+"  "+b.key))
	}
	return out
}

// presses are keys, typed one after another.
func presses(m *consoleModel, keys ...string) {
	for _, k := range keys {
		press(m, k)
	}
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

// Spec 0086 row 11: times and releases as the console writes them.
func TestTimesAndReleasesAreWrittenShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "<1 s", 999 * time.Millisecond: "<1 s", time.Second: "1 s", 16*time.Second + 40*time.Millisecond: "16 s",
		59*time.Second + 700*time.Millisecond: "1:00", 255 * time.Second: "4:15", 2*time.Hour + 10*time.Minute: "2 h 10 m",
	} {
		t.Run(d.String(), func(t *testing.T) { assert.Equal(t, want, clock(d)) })
	}
	assert.Equal(t, "<1 s", about(300*time.Millisecond), "not ~<1 s")
	assert.Equal(t, "~8 s", about(8*time.Second))
	m := newTestConsole(t, 170, 30, nil)
	one, two := domain.MustParseVersion("1.0.0"), domain.MustParseVersion("1.1.0")
	for _, tc := range []struct {
		name     string
		from, to domain.Version
		want     string
	}{
		{name: "neither", want: ""},
		{name: "to alone", to: one, want: "1.0.0"},
		{name: "from alone", from: one, want: "1.0.0"},
		{name: "the same", from: one, to: one, want: "1.0.0"},
		{name: "both", from: one, to: two, want: "1.0.0 → 1.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, m.opRelease(domain.OperationRecord{From: tc.from, To: tc.to}))
		})
	}
}
