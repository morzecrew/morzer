package tty

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/views"
)

func fleetRow(product, id string, sig ops.FleetSignature, running int) ops.FleetRowStatus {
	services := 2
	return ops.FleetRowStatus{
		Target: "s3://fleet/acme", Key: "fleet/" + id + ".json", Product: product, InstallationID: id,
		Signature: sig, Expected: true, Age: "5m",
		Row: &domain.FleetRow{Product: product, InstallationID: id, Version: "1.2.0",
			Health: domain.FleetHealth{Services: &services, Running: &running}},
	}
}

// tableLine is the table's part of the one screen line naming what: right of
// the rail, where the rail is drawn, and left of the preview.
func tableLine(t *testing.T, view, what string) string {
	t.Helper()
	rail := strings.Contains(view, " Installations "+unicodeGlyphs.h)
	for _, l := range strings.Split(view, "\n") {
		if rail {
			l = ansi.Cut(l, railW, ui.Width(l))
		}
		if left, _, _ := strings.Cut(l, "││"); strings.Contains(left, what) {
			return left
		}
	}
	require.Failf(t, "no row names it", "%q is not in:\n%s", what, view)
	return ""
}

// lineOf is the one line of the screen naming what, which must exist.
func lineOf(t *testing.T, view, what string) string {
	t.Helper()
	for _, l := range strings.Split(view, "\n") {
		if strings.Contains(l, what) {
			return l
		}
	}
	require.Failf(t, "no line names it", "%q is not in:\n%s", what, view)
	return ""
}

// T16: a missing, stale, unsigned, forged or unreadable row is never drawn as
// a healthy one. Each cell is `fleet ls`'s, so each says what it is.
func TestNoMissingStaleOrInvalidFleetRowIsShownHealthy(t *testing.T) {
	m := newTestConsole(t, 160, 60, nil)
	listed(m, entries("demo"), nil)
	press(m, "6")
	assert.Contains(t, shown(m), "not read: r reads the fleet's rows off this installation's targets",
		"opening the panel reads nothing (decision 15)")
	m.readPanel(panelFleet)

	verified := fleetRow("alpha", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA", ops.FleetVerified, 2)
	stale := fleetRow("wiki", "inst_01BBBBBBBBBBBBBBBBBBBBBBBB", ops.FleetVerified, 2)
	stale.Age, stale.Stale = "3d", true
	absent := ops.FleetRowStatus{Product: "edge", InstallationID: "inst_01CCCCCCCCCCCCCCCCCCCCCCCC", Expected: true, Absent: true}
	forged := ops.FleetRowStatus{Target: "s3://fleet/acme", Key: "fleet/inst_01DDDDDDDDDDDDDDDDDDDDDDDD.json",
		InstallationID: "inst_01DDDDDDDDDDDDDDDDDDDDDDDD", Signature: ops.FleetSignedByAnotherKey, Expected: true, Age: "5m",
		Problem: "signed by a key the roster does not bind to this installation"}
	unsigned := ops.FleetRowStatus{Target: "s3://fleet/acme", Key: "fleet/inst_01EEEEEEEEEEEEEEEEEEEEEEEE.json",
		InstallationID: "inst_01EEEEEEEEEEEEEEEEEEEEEEEE", Signature: ops.FleetMissingSignature, Expected: true, Age: "5m",
		Problem: "the roster names a key for it and the row carries no signature"}
	broken := ops.FleetRowStatus{Target: "s3://fleet/acme", Key: "fleet/inst_01FFFFFFFFFFFFFFFFFFFFFFFF.json",
		Problem: "the row will not parse"}
	answer(m, panelFleet, ops.FleetReport{
		Targets: []string{"s3://fleet/acme"}, Expected: 5, StaleAfter: "24h0m0s",
		Rows: []ops.FleetRowStatus{verified, stale, absent, forged, unsigned, broken},
	}, nil)

	view := shown(m)
	assert.Contains(t, tableLine(t, view, "alpha"), "2/2 up")
	assert.Contains(t, tableLine(t, view, "wiki"), "(stale)", "a stale row says so beside its health")
	// The rest by their rows, whose names a narrow column may cut.
	for _, r := range m.listRows(int(viewFleet)) {
		if r.label == "alpha" || r.label == "wiki" {
			continue
		}
		assert.Equal(t, levelFail, r.level, r.label)
		assert.NotContains(t, stripped(r.cells[2]), "up", r.label)
	}
	assert.Len(t, m.listRows(int(viewFleet)), 6)
	// Each row's problem in full where the cursor shows it.
	for _, row := range []ops.FleetRowStatus{forged, broken} {
		m.nav.list(int(viewFleet)).key = fleetKey(views.FleetRow{Target: row.Target, Key: row.Key})
		assert.Contains(t, previewText(m), row.Problem)
	}

	// A narrow terminal gives the health less room, and the stale mark
	// still stands beside it.
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 60})
	assert.Contains(t, tableLine(t, shown(m), "wiki"), "(stale)", "a narrow table dropped the stale mark")
}

// Without a roster the panel says it can authenticate nothing, on every read.
func TestAFleetPanelWithNoRosterSaysItCannotAuthenticate(t *testing.T) {
	m := newTestConsole(t, 160, 60, nil)
	listed(m, entries("demo"), nil)
	press(m, "6")
	m.readPanel(panelFleet)
	row := fleetRow("demo", "inst_01AAAAAAAAAAAAAAAAAAAAAAAA", ops.FleetSigned, 2)
	answer(m, panelFleet, ops.FleetReport{
		Targets: []string{"s3://fleet/acme"}, Rows: []ops.FleetRowStatus{row},
		Limitations: []string{"no roster: no row's signature is checked, and an installation that never published cannot appear"},
	}, nil)
	view := shown(m)
	assert.Contains(t, view, "no roster: no row's signature is checked")
	assert.NotContains(t, view, "verified")
}
