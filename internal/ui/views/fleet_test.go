package views_test

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// The fleet table's job is to be honest at a glance, and the two ways it can
// fail are both about a cell that reads as a measurement when it is not.
//
// `0/0 up` for a runtime that never answered looks exactly like a deployment
// whose services are all stopped. A missing row for an object that would not
// parse looks exactly like a machine nobody has installed. Both are asserted
// against the rendered text rather than against the struct, because the struct
// has the distinction and the question is whether the reader is shown it.

func fleetRow(product string) views.FleetRow {
	running, services, drift := 2, 2, 0
	taken := domain.NewTime(time.Date(2026, 11, 23, 3, 0, 12, 0, time.UTC))
	recovery := true
	return views.FleetRow{
		Target:         "s3://fleet.example/rows",
		Key:            "fleet/" + product + "/inst_01/status.json",
		Product:        product,
		InstallationID: "inst_01",
		Signature:      "signed",
		Age:            "12m0s ago",
		BackupAge:      "6h0m0s ago",
		Row: &domain.FleetRow{
			Schema:         domain.FleetSchemaVersion,
			Product:        product,
			InstallationID: "inst_01",
			Version:        "1.4.0",
			Health:         domain.FleetHealth{Running: &running, Services: &services},
			Drift:          domain.FleetDrift{Targets: &drift},
			Backup: &domain.FleetBackup{
				Targets: 1, LastAt: &taken, PushedAt: &taken, RecoveryRecipient: &recovery,
			},
		},
	}
}

// fleetMixed is one report holding every shape a row can take.
func fleetMixed() views.Fleet {
	down, three := 0, 3
	oneTarget := 1

	healthy := fleetRow("acme")

	stopped := fleetRow("beta")
	stopped.Row.Health = domain.FleetHealth{Running: &down, Services: &three}
	newer := domain.NewTime(stopped.Row.Backup.LastAt.Add(24 * time.Hour))
	stopped.Row.Backup.LastAt = &newer
	stopped.BackupAge = "30h0m0s ago"

	unchecked := fleetRow("gamma")
	unchecked.Row.Health = domain.FleetHealth{
		Problem: "cannot reach the container runtime",
	}
	unchecked.Row.Drift = domain.FleetDrift{Problem: "no release is installed"}
	unchecked.Row.Backup = &domain.FleetBackup{
		Targets: 1, Problem: "cannot read the backup push record",
	}
	unchecked.BackupAge = ""
	unchecked.Age = "4h0m0s ago"
	unchecked.Stale = true

	sandbox := fleetRow("sandbox")
	sandbox.Row.Mode = domain.ModeDev
	sandbox.Signature = "unsigned"
	sandbox.Row.Drift = domain.FleetDrift{Targets: &oneTarget}
	sandbox.Row.Health.Attention = 1
	sandbox.Row.Backup.PushedAt = nil
	sandbox.BackupAge = ""

	future := fleetRow("delta")
	future.Age = "in 3h0m0s"
	off := false
	future.Row.Backup = &domain.FleetBackup{Scheduled: &off}
	future.BackupAge = ""

	unreadable := views.FleetRow{
		Target:         "s3://fleet.example/rows",
		Key:            "fleet/epsilon/inst_09/status.json",
		Product:        "epsilon",
		InstallationID: "inst_09",
		Signature:      "signed",
		Problem:        "it was written by a newer manager (schema 2, this manager reads 1)",
	}

	return views.Fleet{
		Targets:    []string{"s3://fleet.example/rows"},
		StaleAfter: "24h0m0s",
		Rows: []views.FleetRow{
			healthy, stopped, unchecked, sandbox, future, unreadable,
		},
		Limitations: []string{
			"no roster was given, so no row below is authenticated and no absent " +
				"installation can be shown; both need the roster that binds an " +
				"installation id to a public key",
		},
	}
}

// fleetRostered is the same table read with a roster, which is the arrangement
// an operator is in when something has actually gone wrong.
func fleetRostered() views.Fleet {
	verified := fleetRow("acme")
	verified.Signature = "verified"
	verified.Expected = true

	overwritten := fleetRow("beta")
	overwritten.Signature = "signed-by-another-key"
	overwritten.Expected = true
	overwritten.Row = nil
	overwritten.Age = ""
	overwritten.Problem = "signed by a key the roster does not name"

	stranger := fleetRow("gamma")
	stranger.Signature = "signed"
	// Published by a manager before schema 4, which carries no block.
	stranger.Row.Backup = nil
	stranger.BackupAge = ""

	absent := views.FleetRow{
		Key:            "fleet/delta/inst_07/status.json",
		Product:        "delta",
		InstallationID: "inst_07",
		Expected:       true,
		Absent:         true,
		Problem:        "the roster expects this installation; no target holds a row",
	}

	return views.Fleet{
		Targets:    []string{"s3://fleet.example/rows"},
		Expected:   3,
		StaleAfter: "24h0m0s",
		Rows:       []views.FleetRow{verified, overwritten, stranger, absent},
		Limitations: []string{
			"every verdict below is against the roster you supplied: it is what " +
				"says which installations exist and which key each one signs " +
				"with, and nothing here can check that it is right",
		},
	}
}

// The row an operator came for is a row, and it is legible as one.
//
// An installation that stopped publishing is structurally invisible without a
// roster: listing a prefix shows exactly the population that is fine. So the
// rendering of the one line the roster buys is worth pinning here, where it
// meets a reader, and not only at the operation that computes it.
func TestAnAbsentInstallationIsRenderedAsALine(t *testing.T) {
	out := render(t, 100, fleetRostered())

	assert.Contains(t, out, "delta/inst_07",
		"an installation the roster expects and nothing published was not shown")
	assert.Contains(t, out, "the roster expects this installation; no target holds a row")
	assert.Contains(t, out, "the roster expects 3 installation(s); 2 published a row and 1 did not",
		"the table does not say how much of the expected fleet reported")

	// The headline counts what the target holds, and the absent line is not
	// on it. Three rows were published here; the fourth line of the table
	// exists because nothing was. A title saying `4 row(s) on s3://...` is
	// read first and is wrong about the one row the roster was added to
	// surface.
	assert.Contains(t, out, "3 row(s) on s3://fleet.example/rows",
		"the headline counted a row no target holds")

	// Not `unsigned`: there is no row, so nothing could have been signed,
	// and the ordinary state of a machine with no key is the most
	// reassuring possible spelling of the most alarming line in the table.
	assert.NotContains(t, out, "unsigned")
}

// A fleet that went dark says so on the first line.
//
// The boundary the headline count exists for. Every row here is synthesised
// from the roster because no target holds any of them, so a title counting
// table lines would open the most alarming report this tool can produce with
// the sentence "1 row(s) on s3://fleet.example/rows" -- a claim that the
// bucket holds something, printed above a table saying it holds nothing.
func TestAFleetThatPublishedNothingIsNotCountedAsRows(t *testing.T) {
	out := render(t, 100, views.Fleet{
		Targets:    []string{"s3://fleet.example/rows"},
		Expected:   1,
		StaleAfter: "24h0m0s",
		Rows: []views.FleetRow{{
			Key:            "fleet/delta/inst_07/status.json",
			Product:        "delta",
			InstallationID: "inst_07",
			Expected:       true,
			Absent:         true,
			Problem:        "the roster expects this installation; no target holds a row",
		}},
	})

	assert.Contains(t, out, "0 row(s) on s3://fleet.example/rows",
		"a target holding nothing was reported as holding a row")
	assert.Contains(t, out, "delta/inst_07",
		"the installation that published nothing was not shown")
}

// The overwrite is loud, and the row it forged is not rendered.
func TestARowSignedByAnUnnamedKeyIsRenderedAsSuch(t *testing.T) {
	out := render(t, 100, fleetRostered())

	assert.Contains(t, out, "signed-by-another-key")
	assert.Contains(t, out, "roster does not name")

	// Counted rather than matched as a substring spanning the line break.
	// The product cell is the first column, so `"1.4.0\n  beta"` would need
	// a line *ending* in a version, and every line ends in its signature
	// cell -- an assertion that cannot match is one that cannot fail, and
	// this is the branch's fail-closed property.
	//
	// Two rows earned a payload: acme, which verified, and gamma, which the
	// roster does not name. beta's bytes were signed by a key the roster
	// does not name and delta published nothing, so a third version in the
	// output is a payload rendered for a row that did not earn one.
	assert.Equal(t, 2, strings.Count(out, "1.4.0"),
		"the payload of a row that failed verification was rendered")

	// And a row from an installation the roster says nothing about is
	// noted rather than failed: a roster covering three of twelve machines
	// is a legitimate way to adopt this.
	assert.Contains(t, out, "the roster does not name this installation")
}

// A runtime that did not answer must not render as a deployment that is down.
//
// The distinction the payload carries as an absent count rather than a zero,
// asserted where it actually matters: in the characters an operator reads.
func TestARuntimeThatDidNotAnswerDoesNotRenderAsZero(t *testing.T) {
	out := render(t, 100, fleetMixed())

	assert.Contains(t, out, "0/3 up", "a deployment that is down lost its count")
	assert.Contains(t, out, "not checked",
		"a runtime that did not answer rendered as a measurement")
	assert.NotContains(t, out, "0/0 up",
		"a runtime that did not answer rendered as a deployment with no services")
}

// A row nobody can read appears, with its reason.
func TestAnUnreadableRowIsRendered(t *testing.T) {
	out := render(t, 100, fleetMixed())

	assert.Contains(t, out, "epsilon",
		"a row that could not be read was dropped from the table")
	assert.Contains(t, out, "newer manager",
		"the row is listed without saying why it cannot be read")
}

// A row that *was* read still says why a measurement is missing.
//
// The publisher collected `health.problem` and `drift.problem` precisely so
// somebody could act on them. Rendering only `not checked` in the cell told an
// operator that a measurement was missing and not why -- which on a fleet
// screen means going to each machine to find out, and is the whole reason the
// row carries the sentence.
func TestTheReasonAMeasurementIsMissingIsRendered(t *testing.T) {
	out := render(t, 100, fleetMixed())

	assert.Contains(t, out, "cannot reach the container runtime",
		"the row says why health was not taken and the table does not")
	assert.Contains(t, out, "no release is installed",
		"the row says why drift was not measured and the table does not")
}

// The limitations are printed, every run.
//
// RFC 0026 §8 permits this phase to exist only because the reader states them.
// A table rendered without them is the complete-looking table the whole design
// is written against, so it is asserted here as well as at the operation.
// TestTheBackupColumnSaysWhereTheBackupsAre is RFC 0061 §5.4: each state of
// the block reads as itself, and a read that failed never reads as `none left`.
func TestTheBackupColumnSaysWhereTheBackupsAre(t *testing.T) {
	mixed := fleetMixed()
	noRecovery := false
	for i := range mixed.Rows {
		if mixed.Rows[i].Product == "sandbox" {
			mixed.Rows[i].Row.Backup.RecoveryRecipient = &noRecovery
		}
	}
	out := render(t, 200, mixed)

	for product, want := range map[string]string{
		"acme":    "6h0m0s ago",
		"beta":    "30h0m0s ago (behind)",
		"gamma":   "unknown",
		"sandbox": "none left, no recovery key",
		"delta":   "elsewhere",
	} {
		t.Run(product, func(t *testing.T) {
			assert.Contains(t, fleetLine(t, out, product), want)
		})
	}
	assert.Contains(t, out, "backup: cannot read the backup push record",
		"the reason the column says unknown must be rendered below the table")
	assert.NotContains(t, fleetLine(t, out, "gamma"), "none left",
		"a push record that could not be read must not read as nothing having left")

	rostered := render(t, 200, fleetRostered())
	assert.Contains(t, fleetLine(t, rostered, "gamma"), "—",
		"a schema 3 row carries no block, and shows a dash")
}

// fleetLine is the table's line for a product: the first line it starts.
func fleetLine(t *testing.T, out, product string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), product+" ") {
			return line
		}
	}
	t.Fatalf("no line for %s in:\n%s", product, out)
	return ""
}

func TestTheLimitationsAreRendered(t *testing.T) {
	out := render(t, 100, fleetMixed())

	assert.Contains(t, out, "roster")
	assert.Contains(t, out, "authenticated")
	assert.Contains(t, out, "24h0m0s",
		"a staleness verdict was rendered without the threshold it was judged against")
}

// A sandbox is marked, and a clock that is wrong is visible.
func TestASandboxAndAWrongClockAreVisible(t *testing.T) {
	out := render(t, 100, fleetMixed())

	assert.Contains(t, out, "sandbox (dev)",
		"a sandbox rendered exactly like a production machine")
	assert.Contains(t, out, "in 3h",
		"a row published in the future rendered as an ordinary age")
	assert.Contains(t, out, "need attention")
}

// A stale row says so once, at every width.
//
// The stale mark lives in the published column, and a narrow terminal hides
// it. The health a stale row shows is the last one it reported, so without the
// mark it reads as current (RFC 0073 §5.5, T16), and the footer's threshold
// does not say which row crossed it. Down to widths that cut the health cell.
func TestAStaleRowSaysSoAtEveryWidth(t *testing.T) {
	hidden := false
	for width := 21; width <= 160; width++ {
		out := render(t, width, fleetMixed())
		hidden = hidden || strings.Contains(out, "published hidden")

		assert.Equalf(t, 1, strings.Count(fleetLine(t, out, "gamma"), "(stale)"),
			"the stale row's mark at %d columns:\n%s", width, out)
		for _, fresh := range []string{"acme", "beta", "sandbox", "delta"} {
			assert.NotContainsf(t, fleetLine(t, out, fresh), "stale", "%s at %d", fresh, width)
		}
	}
	require.True(t, hidden, "no width hid the published column, so this tests nothing")
}

// An empty target says so rather than printing a bare table.
func TestAnEmptyFleetSaysSo(t *testing.T) {
	out := render(t, 100, views.Fleet{
		Targets:     []string{"s3://fleet.example/rows"},
		Limitations: []string{"no roster was given"},
	})
	require.Contains(t, out, "no rows have been published here")
}

// fleetFixtures pins the table at every width.
//
// One fixture rather than several, and deliberately a crowded one: the point of
// the golden file here is the *mixture* -- a measured zero beside an unmeasured
// one, a sandbox beside production, a row that would not parse beside five that
// did. Splitting them into tidy fixtures would render each case in isolation,
// which is the one arrangement an operator never sees.
func fleetFixtures() []fixture {
	return []fixture{{
		name:  "fleet",
		value: fleetMixed(),
		fields: []string{
			"acme", "0/3 up", "not checked", "sandbox (dev)", "in 3h",
			"epsilon", "newer manager", "roster", "24h0m0s",
		},
	}, {
		name:  "fleet-roster",
		value: fleetRostered(),
		fields: []string{
			"verified", "signed-by-another-key", "delta/inst_07",
			"no target holds a row", "roster expects 3",
		},
	}, {
		name:   "fleet-empty",
		value:  views.Fleet{Targets: []string{"s3://fleet.example/rows"}, Limitations: []string{"no roster was given"}},
		fields: []string{"no rows have been published here", "no roster"},
	}}
}

// RFC 0078 §5.4: a row with a post-quantum set beside it says so in its
// signature cell, and its --json row carries the coverage the report found.
func TestARowNotesASignatureSetBesideIt(t *testing.T) {
	cov := []domain.SuiteCoverage{
		{Suite: domain.SuiteMinisign, Result: domain.CoverageVerified},
		{Suite: domain.SuiteMLDSA65, Result: domain.CoverageUnverified},
	}
	fleet := views.FleetOf(ops.FleetReport{Targets: []string{"file:///offsite"}, Rows: []ops.FleetRowStatus{
		{Target: "file:///offsite", Key: "fleet/acme/inst_1/status.json", Product: "acme", InstallationID: "inst_1",
			Signature: ops.FleetVerified, Signatures: cov},
	}})
	assert.Equal(t, cov, fleet.Rows[0].Signatures)
	assert.Contains(t, fleetLine(t, render(t, 160, fleet), "acme/inst_1"), "verified, mldsa65 unverified")
}
