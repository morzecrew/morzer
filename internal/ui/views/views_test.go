package views_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// flatten normalises whitespace, so an assertion about information is not an
// assertion about layout.
func flatten(s string) string { return strings.Join(strings.Fields(stripANSI(s)), " ") }

// TestEveryReportTypeHasAView is §6's runtime half.
//
// The compile-time half is the type parameter on ui.Register. This is the half
// that fails the build rather than an operator's terminal when a command starts
// rendering a report nobody wrote a view for: app.render returns an internal
// error on an unregistered type, and an internal error discovered in production
// is a defect discovered by the wrong person.
func TestEveryReportTypeHasAView(t *testing.T) {
	want := []any{
		ops.Status{},
		ops.DoctorReport{},
		views.Verbose{},
		ops.ConfigReport{},
		views.DescribedConfig{},
		ops.SettingsReport{},
		ops.SyncStatusReport{},
		ops.FleetReport{},
		views.Version{},
		views.KeyPair{},
		views.Value{},
		views.Release{},
		views.Verified{},
		views.Built{},
		[]ports.SecretMetadata{},
		views.DescribedSecrets{},
		[]ports.RenderedFile{},
		[]ports.Recipient{},
		[]ports.BackupRef{},
		ports.BackupManifest{},
		[]ops.ReleaseEntry{},
		[]ops.RemoteBackup{},
		[]ops.TargetStatus{},
		[]ops.InstallationEntry{},
		views.WithServices{},
		views.Verification{},
		views.AttestationLog{},
		ops.SupportReport{},
		ops.SupportInspectReport{},
		ops.RedactCheckReport{},
		ops.TrustReport{},
		[]ops.TaskEntry{},
		ops.History{},
		domain.OperationRecord{},
	}

	for _, report := range want {
		var b bytes.Buffer
		require.NoErrorf(t, ui.Render(&b, ui.ModePlain, nil, report),
			"%T reaches app.render and has no view", report)
	}
}

// TestAnUnregisteredReportIsAnErrorNotSilence.
//
// The failure mode this rules out is the worst one a renderer has: a command
// that runs, exits 0 and prints nothing, because the value fell through a type
// switch nobody updated.
func TestAnUnregisteredReportIsAnErrorNotSilence(t *testing.T) {
	type unknownReport struct{ Field string }

	var b bytes.Buffer
	err := ui.Render(&b, ui.ModePlain, nil, unknownReport{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "unknownReport")
	require.Empty(t, b.String())
}

// TestDoctorGroupsByCategoryInFirstSeenOrder.
//
// Categories appear where their first check ran and a category's checks stay
// adjacent, which is what ui.GroupChecks produces. Neither alphabetical nor
// execution order: a storage check running between two tools checks must not
// split the tools group.
func TestDoctorGroupsByCategoryInFirstSeenOrder(t *testing.T) {
	report := ops.DoctorReport{Results: []events.CheckResult{
		{Category: "tools", Description: "docker version", Status: events.CheckOK},
		{Category: "storage", Description: "free disk space", Status: events.CheckOK},
		{Category: "tools", Description: "compose version", Status: events.CheckOK},
		{Category: "secrets", Description: "age identity present", Status: events.CheckOK},
	}}

	out := render(t, 100, views.Verbose{DoctorReport: report})

	tools, storage, secrets := strings.Index(out, "tools"),
		strings.Index(out, "storage"), strings.Index(out, "secrets")
	require.Greater(t, storage, tools, "categories are not in first-seen order:\n%s", out)
	require.Greater(t, secrets, storage, "categories are not in first-seen order:\n%s", out)

	toolsBlock := out[tools:storage]
	require.Contains(t, toolsBlock, "docker version", "the tools group was split:\n%s", out)
	require.Contains(t, toolsBlock, "compose version", "the tools group was split:\n%s", out)
}

// TestDoctorCollapsesPassingGroupsAndVerboseExpands is the density rule.
//
// Asserted against a fixture rather than a live run, so what is pinned is the
// rule and not what a particular machine's checks happen to find. Three claims,
// because any one of them passes on a renderer that gets the other two wrong: a
// clean group is one line, a single warning expands exactly its own group, and
// --verbose expands all of them.
func TestDoctorCollapsesPassingGroupsAndVerboseExpands(t *testing.T) {
	clean := ops.DoctorReport{Results: []events.CheckResult{
		{Category: "tools", Description: "docker version", Status: events.CheckOK},
		{Category: "tools", Description: "compose version", Status: events.CheckOK},
		{Category: "storage", Description: "free disk space", Status: events.CheckOK},
	}}

	collapsed := render(t, 100, clean)
	require.NotContains(t, collapsed, "docker version",
		"a passing group was expanded:\n%s", collapsed)
	require.Contains(t, collapsed, "2 checks", "the collapsed group does not say how many")
	require.Contains(t, collapsed, "1 check", "a single check is reported as \"1 checks\"")

	// One warning, in tools. Its group expands; storage does not.
	warned := clean
	warned.Results = append([]events.CheckResult(nil), clean.Results...)
	warned.Results[1].Status = events.CheckWarn
	warned.Results[1].Message = "compose 2.20 is older than the release asks for"

	partial := render(t, 100, warned)
	require.Contains(t, partial, "compose version", "the warned check is hidden")
	require.Contains(t, partial, "older than the release asks for")
	require.NotContains(t, partial, "docker version",
		"a passing check in the warned group was expanded too:\n%s", partial)
	require.NotContains(t, partial, "free disk space",
		"an unrelated group expanded:\n%s", partial)

	verbose := render(t, 100, views.Verbose{DoctorReport: warned})
	for _, want := range []string{"docker version", "compose version", "free disk space"} {
		require.Containsf(t, verbose, want, "--verbose hid %q:\n%s", want, verbose)
	}
}

// TestEveryStateIsDistinguishableWithoutColour is the accessibility half, and
// the one that quietly rots.
//
// NO_COLOR, a monochrome console, a colour-blind reader and a pipe into a file
// are supported targets rather than degraded ones. Rendered with colour off, a
// passing check, a warning and a failure must still be three different things.
func TestEveryStateIsDistinguishableWithoutColour(t *testing.T) {
	report := ops.DoctorReport{Results: []events.CheckResult{
		{Category: "tools", Description: "docker version", Status: events.CheckOK},
		{Category: "network", Description: "registry reachable", Status: events.CheckWarn, Message: "timeout"},
		{Category: "runtime", Description: "images present", Status: events.CheckFail, Message: "2 missing"},
	}}

	t.Setenv("COLUMNS", "100")
	var b bytes.Buffer
	require.NoError(t, ui.Render(&b, ui.ModeRich, theme.New(false, false), views.Verbose{DoctorReport: report}))
	out := b.String()

	require.NotContains(t, out, "\x1b", "colour was disabled and the output is styled anyway")
	sym := theme.ASCIISymbols
	for name, symbol := range map[string]string{"ok": sym.OK, "warn": sym.Warn, "fail": sym.Fail} {
		require.Containsf(t, out, symbol, "no %s marker (%q) in a monochrome report:\n%s", name, symbol, out)
	}
}

// TestTheConfigViewNamesTheSourceWithoutColour.
//
// Highlighting an operator-set value is the fast path; the word is what survives
// a pipe, a CI log and a monochrome terminal.
func TestTheConfigViewNamesTheSourceWithoutColour(t *testing.T) {
	out := flatten(render(t, 100, configReport()))
	require.Contains(t, out, "installation",
		"a monochrome reader cannot tell a chosen value from a default:\n%s", out)
	require.Contains(t, out, "release")
}

// A text value is shown as its first line and a count, so its row is one line
// tall; the rest of the value is never printed here (RFC 0054 decision 10).
func TestTheConfigViewShowsATextValuesFirstLine(t *testing.T) {
	report := configReport()
	report.Parameters = append(report.Parameters,
		ops.ConfigEntry{Name: "rules", Type: "text", Value: "DOMAIN-SUFFIX,a.example\nDOMAIN-SUFFIX,b.example\nlast", Source: "installation"},
		ops.ConfigEntry{Name: "motd", Type: "text", Value: "", Source: "release"})

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, mode, theme.New(false, false), report))
		out := b.String()
		require.Containsf(t, out, "DOMAIN-SUFFIX,a.example (3 lines)", "%s:\n%s", mode, out)
		require.NotContainsf(t, out, "b.example", "%s printed the rest of the value:\n%s", mode, out)
		require.NotContainsf(t, out, "(0 lines)", "%s counted an empty value:\n%s", mode, out)
	}
}

// What a document left for the staged release is shown apart from the values in
// force, under the release it was checked against, and a text value as its
// first line and a count, as above (RFC 0058 §5.4).
func TestTheConfigViewShowsPendingValuesApart(t *testing.T) {
	report := configReport()
	report.Pending = &ops.ConfigPending{Release: "1.3.0", Parameters: []ops.ConfigPendingValue{
		{Name: "admin_email", Value: "ops@example.test"},
		{Name: "rules", Value: "DOMAIN-SUFFIX,a.example\nDOMAIN-SUFFIX,b.example"},
	}}

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, mode, theme.New(false, false), report))
		out := b.String()
		require.Containsf(t, out, "pending for 1.3.0", "%s:\n%s", mode, out)
		require.Containsf(t, out, "ops@example.test", "%s:\n%s", mode, out)
		require.Containsf(t, out, "DOMAIN-SUFFIX,a.example (2 lines)", "%s:\n%s", mode, out)
		require.NotContainsf(t, out, "b.example", "%s printed the rest of the value:\n%s", mode, out)
	}
}

// A value recorded for a parameter the release no longer declares is reported
// beneath the table, with the command that clears it, rather than hidden.
func TestTheConfigViewReportsStaleValues(t *testing.T) {
	t.Setenv("COLUMNS", "100")
	declaring := configReport()
	declaring.Stale = []string{"legacy_flag", "old_mode"}
	// A release that dropped every parameter leaves only stale values; they
	// are the one thing left to report, not hidden behind "declares none".
	none := declaring
	none.Parameters = nil

	for name, report := range map[string]ops.ConfigReport{"declaring": declaring, "declaring none": none} {
		for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
			t.Run(name+"/"+string(mode), func(t *testing.T) {
				var b bytes.Buffer
				require.NoError(t, ui.Render(&b, mode, theme.New(false, false), report))
				out := flatten(b.String())
				require.Contains(t, out, "recorded but no longer declared: legacy_flag, old_mode")
				require.Contains(t, out, "clear with: morzer config unset legacy_flag old_mode")
			})
		}
	}
}

// A value a release or an operator chose is shown as what it holds, so an
// escape sequence in it is printed, not obeyed by the terminal.
func TestTheConfigViewQuotesWhatATerminalWouldObey(t *testing.T) {
	report := configReport()
	report.Parameters = append(report.Parameters,
		ops.ConfigEntry{Name: "banner", Type: "text", Value: "\x1b]0;owned\x07title\nmore", Source: "release"},
		ops.ConfigEntry{Name: "motd", Type: "string", Value: "\x1b[2Jcleared", Source: "release"})

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, mode, theme.New(false, false), report))
		out := b.String()
		require.NotContainsf(t, out, "\x1b]0;", "%s printed an escape sequence raw:\n%q", mode, out)
		require.NotContainsf(t, out, "\x1b[2J", "%s printed an escape sequence raw:\n%q", mode, out)
		require.Containsf(t, out, `"\x1b]0;owned\atitle"`, "%s:\n%s", mode, out)
	}
}

// A manifest is read from a backup that may have been fetched from somewhere
// else, so what it names is shown as it holds, not obeyed by the terminal.
func TestBackupInspectQuotesWhatATerminalWouldObey(t *testing.T) {
	manifest := ports.BackupManifest{
		SchemaVersion: 5, ID: "20260810T091500Z", Product: "demo\x1b]0;owned\x07",
		Reason: "nightly\x1b[2J",
		Components: []ports.ComponentRecord{{
			Component: ports.ComponentVolumes, Path: "volumes/\x1b[2Jdata.tar.zst.age", Size: 1,
			Volume: &ports.VolumeRecord{Volume: "data\x1b[2J", Consistency: ports.ConsistencyCold},
		}},
		Uncaptured: []ports.UncapturedVolume{{Volume: "spool\x1b[2J", Reason: "excluded\x1b[2J"}},
	}

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, mode, theme.New(false, false), manifest))
		out := b.String()
		require.NotContainsf(t, out, "\x1b]0;", "%s printed an escape sequence raw:\n%q", mode, out)
		require.NotContainsf(t, out, "\x1b[2J", "%s printed an escape sequence raw:\n%q", mode, out)
		for _, quoted := range []string{`"volumes/\x1b[2Jdata.tar.zst.age"`, `"spool\x1b[2J"`, `"excluded\x1b[2J"`} {
			require.Containsf(t, out, quoted, "%s:\n%s", mode, out)
		}
	}
}

// TestAParameterWithNoServicesSaysSo stops an operator assuming a change took
// effect. There is nothing to re-create, so it waits for the next apply.
func TestAParameterWithNoServicesSaysSo(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, mode, theme.New(false, false),
			views.DescribedConfig{ConfigReport: configReport()}))
		require.Containsf(t, flatten(b.String()), "next apply",
			"%s does not say that site_name waits for an apply:\n%s", mode, b.String())
	}
}

// `config list` is the table. What the release says about each parameter is
// asked for with --describe: a block per parameter beneath a table read in one
// glance was dozens of paragraphs for a release with dozens of parameters.
func TestTheConfigListLeavesTheDetailToDescribe(t *testing.T) {
	t.Setenv("COLUMNS", "100")
	detail := []string{
		"the port the reverse proxy listens on", "shown in the page header",
		"re-creates: proxy", "next apply",
	}

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var listed, described bytes.Buffer
		require.NoError(t, ui.Render(&listed, mode, theme.New(false, false), configReport()))
		require.NoError(t, ui.Render(&described, mode, theme.New(false, false),
			views.DescribedConfig{ConfigReport: configReport()}))

		require.Containsf(t, listed.String(), "site_name", "%s lost the table:\n%s", mode, listed.String())
		for _, line := range detail {
			require.NotContainsf(t, flatten(listed.String()), line,
				"%s printed the detail unasked:\n%s", mode, listed.String())
			require.Containsf(t, flatten(described.String()), line,
				"%s --describe left out %q:\n%s", mode, line, described.String())
		}
	}
}

// `secret list` is the table, and --describe adds what the installed release
// says about each secret listed. A secret the release does not declare has
// nothing to say, and says nothing.
func TestTheSecretListLeavesTheDescriptionsToDescribe(t *testing.T) {
	t.Setenv("COLUMNS", "100")
	secrets := []ports.SecretMetadata{
		{Name: "db_password", Fingerprint: "ec778838e623", Length: 32},
		{Name: "legacy_token", Fingerprint: "0f1a2b3c4d5e", Length: 24},
	}
	schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
		{Name: "db_password", Description: "PostgreSQL password for the application role"},
	}}

	for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
		var listed, described bytes.Buffer
		require.NoError(t, ui.Render(&listed, mode, theme.New(false, false), secrets))
		require.NoError(t, ui.Render(&described, mode, theme.New(false, false),
			views.DescribedSecrets{Secrets: secrets, Schema: schema}))

		require.NotContainsf(t, listed.String(), "PostgreSQL password",
			"%s printed a description unasked:\n%s", mode, listed.String())
		require.Containsf(t, described.String(), "PostgreSQL password for the application role",
			"%s --describe left out the description:\n%s", mode, described.String())
		require.Containsf(t, described.String(), "legacy_token",
			"%s --describe dropped an undeclared secret from the table:\n%s", mode, described.String())
		require.Equalf(t, 1, strings.Count(described.String(), "legacy_token"),
			"%s --describe gave an undeclared secret a block:\n%s", mode, described.String())
	}
}

// A description is the release's text, shown as what it holds: an escape
// sequence in one is printed, not obeyed by the terminal, in both views that
// --describe draws.
func TestTheDescriptionsQuoteWhatATerminalWouldObey(t *testing.T) {
	t.Setenv("COLUMNS", "100")
	config := configReport()
	config.Parameters[0].Description = "\x1b]0;owned\x07title"
	// A folded YAML block ends in a newline, which is not worth quoting.
	config.Parameters[1].Description = "shown in the page header\n"
	secrets := views.DescribedSecrets{
		Secrets: []ports.SecretMetadata{{Name: "db_password", Fingerprint: "ec778838e623", Length: 32}},
		Schema: domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "db_password", Description: "\x1b[2Jcleared"},
		}},
	}

	for _, c := range []struct {
		name   string
		value  any
		quoted string
	}{
		{"config", views.DescribedConfig{ConfigReport: config}, `"\x1b]0;owned\atitle"`},
		{"secrets", secrets, `"\x1b[2Jcleared"`},
	} {
		for _, mode := range []ui.Mode{ui.ModeRich, ui.ModePlain} {
			t.Run(c.name+"/"+string(mode), func(t *testing.T) {
				var b bytes.Buffer
				require.NoError(t, ui.Render(&b, mode, theme.New(false, false), c.value))
				out := b.String()
				require.NotContainsf(t, out, "\x1b]0;", "an escape sequence was printed raw:\n%q", out)
				require.NotContainsf(t, out, "\x1b[2J", "an escape sequence was printed raw:\n%q", out)
				require.Contains(t, out, c.quoted)
				require.NotContainsf(t, out, `"shown in the page header`,
					"a description was quoted for its trailing newline:\n%s", out)
			})
		}
	}
}

// TestANarrowTerminalDropsColumnsRatherThanWrappingCells.
//
// Decision 13. A wrapped cell destroys the alignment that is the only reason to
// draw a table, so the degradation is a declared decision: inessential columns
// go, in reverse declaration order, and a footer says which. The essential ones
// never go — a row whose name is missing identifies nothing.
func TestANarrowTerminalDropsColumnsRatherThanWrappingCells(t *testing.T) {
	wide := render(t, 100, configReport())
	require.Contains(t, wide, "SOURCE", "the source column is missing at full width")

	// Thirty rather than sixty: this table's four columns fit in 40, and a
	// test that asserted a drop at a width where nothing needs dropping
	// would be asserting the opposite of the rule.
	narrow := render(t, 30, configReport())
	require.NotContains(t, narrow, "SOURCE", "nothing was dropped at 30 columns:\n%s", narrow)
	require.Contains(t, narrow, "hidden", "the dropped columns are not reported:\n%s", narrow)
	require.Contains(t, narrow, "site_name", "an essential column was dropped:\n%s", narrow)
}

// TestASquashedTableStillTellsTwoReplicasApart is the one column `ps` and
// `stats` may not drop.
//
// Both draw one row per container, so a scaled service is several rows under
// one name — and without the instance the table degrades into identical rows,
// which is worse than the overflow it was avoiding, because nothing says two of
// them are two. Every other column goes first, and the footer names them.
func TestASquashedTableStillTellsTwoReplicasApart(t *testing.T) {
	image := "ghcr.io/demo/app@sha256:" + strings.Repeat("8a", 32)
	services := []ports.ServiceState{
		{Name: "app", Container: "demo-app-1", State: "running", Health: ports.HealthHealthy,
			Image: image, Status: "Up 3 hours"},
		{Name: "app", Container: "demo-app-2", State: "running", Health: ports.HealthHealthy,
			Image: image, Status: "Up 3 hours"},
	}
	rx := int64(1024)
	stats := []ports.ServiceStats{
		{Service: "app", Container: "demo-app-1", Replica: 1, CPUPercent: 12.3,
			MemoryBytes: 64 << 20, NetRxBytes: &rx, NetTxBytes: &rx},
		{Service: "app", Container: "demo-app-2", Replica: 2, CPUPercent: 0.4,
			MemoryBytes: 32 << 20, NetRxBytes: &rx, NetTxBytes: &rx},
	}

	// Narrow enough that the container is the *next* column a table
	// dropping from the right would take. Wider, the other columns have
	// already made room and it survives whether or not it is essential, so
	// a test there would assert nothing about the rule.
	for name, narrow := range map[string]string{
		"ps":    render(t, 24, services),
		"stats": render(t, 30, stats),
	} {
		require.NotContains(t, narrow, "I/O",
			"%s dropped nothing, so this proves nothing:\n%s", name, narrow)
		require.Contains(t, narrow, "demo-app-1",
			"%s dropped the container column:\n%s", name, narrow)
		require.Contains(t, narrow, "demo-app-2",
			"%s dropped the container column:\n%s", name, narrow)
	}
}

// TestPlainIsLineOrientedNotRichWithoutColour.
//
// Decision 5. A journal and a CI log read plain, so a box drawn in one is noise
// that outlives the terminal that wanted it. The callout keeps its content and
// loses its border.
func TestPlainIsLineOrientedNotRichWithoutColour(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	status := ops.Status{
		Product: "demo",
		NeedsAttention: []ops.Attention{{OperationRecord: domain.OperationRecord{
			ID: "op_01KZPA2222", Type: domain.OpTypeRestore,
			Error: &domain.Error{Message: "the volume copy did not finish"},
		}}},
	}

	var rich, plainOut bytes.Buffer
	require.NoError(t, ui.Render(&rich, ui.ModeRich, theme.New(false, true), status))
	require.NoError(t, ui.Render(&plainOut, ui.ModePlain, nil, status))

	require.Contains(t, rich.String(), "╭", "the styled callout has no border")
	// Every border character, not just the Unicode ones: a plain document
	// carries the ASCII theme, so a callout that took the styled path there
	// would draw `+---+` and slip past an assertion that only knew `╭`.
	for _, border := range []string{"╭", "╮", "╰", "╯", "│", "─", "+-", "-+", "|"} {
		require.NotContainsf(t, plainOut.String(), border,
			"plain drew a box: found %q", border)
	}
	require.Contains(t, plainOut.String(), "the volume copy did not finish",
		"plain lost the callout's content along with its border")
}

// An operation held but not flagged, one a dead process left running, carries
// no hint that says what clears it, so the callout says it; so does a flagged
// one whose hint only sends the operator to doctor, as a failed rollback's
// does. One whose own hint names the clear is not told twice (#856).
func TestTheAttentionCalloutSaysWhatClearsAHeldOperation(t *testing.T) {
	t.Setenv("COLUMNS", "200")
	status := ops.Status{
		Product: "demo",
		NeedsAttention: []ops.Attention{
			{
				OperationRecord: domain.OperationRecord{ID: "op_crashed", Type: domain.OpTypeApply, Status: domain.StatusRunning},
				Remedy:          "resume it with `morzer apply --resume`",
			},
			{
				OperationRecord: domain.OperationRecord{
					ID: "op_flagged", Type: domain.OpTypeUpdate, Status: domain.StatusManualIntervention,
					Error: &domain.Error{Message: "it failed", Hint: "clear it with `morzer status --clear-intervention`"},
				},
				Remedy: "then clear the flag with `morzer status --clear-intervention`",
			},
		},
	}
	rolledBackBadly := ops.Attention{
		OperationRecord: domain.OperationRecord{
			ID: "op_rollback", Type: domain.OpTypeApply, Status: domain.StatusManualIntervention,
			Error: &domain.Error{Message: "the rollback failed", Hint: "run `morzer doctor` to see what state the system is in"},
		},
		Remedy: "then clear the flag with `morzer status --clear-intervention`",
	}

	var out bytes.Buffer
	require.NoError(t, ui.Render(&out, ui.ModePlain, nil, status))
	require.Contains(t, out.String(), "resume it with `morzer apply --resume`")
	require.Equal(t, 1, strings.Count(out.String(), "--clear-intervention"), "a flagged record was told twice:\n%s", out.String())

	out.Reset()
	status.NeedsAttention = []ops.Attention{rolledBackBadly}
	require.NoError(t, ui.Render(&out, ui.ModePlain, nil, status))
	require.Contains(t, out.String(), "`morzer status --clear-intervention`",
		"a flagged record whose hint does not name the clear was not told it")
}

func configReport() ops.ConfigReport {
	return ops.ConfigReport{
		Product: "demo",
		Release: "1.2.0",
		Parameters: []ops.ConfigEntry{
			{
				Name: "http_port", Type: "int", Value: "8080", Source: "installation",
				Description: "the port the reverse proxy listens on",
				Services:    []string{"proxy"},
			},
			{
				Name: "site_name", Type: "string", Value: "Demo", Source: "release",
				Description: "shown in the page header",
			},
		},
	}
}

// TestAStoppedServiceIsMarkedWithoutColour.
//
// Per row, not per report: a summary that says "something is wrong" and a table
// where every row looks alike is the report an operator scrolls past. Colour off,
// because the marker is what a journal, a monochrome console and a colour-blind
// reader all still get.
func TestAStoppedServiceIsMarkedWithoutColour(t *testing.T) {
	status := ops.Status{
		Product: "demo",
		Services: []ports.ServiceState{
			{Name: "app", State: "running", Health: ports.HealthHealthy},
			{Name: "db", State: "exited", ExitCode: 137},
		},
	}

	t.Setenv("COLUMNS", "100")
	var b bytes.Buffer
	require.NoError(t, ui.Render(&b, ui.ModeRich, theme.New(false, false), status))

	sym := theme.ASCIISymbols
	var app, db string
	for _, line := range strings.Split(b.String(), "\n") {
		switch {
		case strings.Contains(line, "app "):
			app = line
		case strings.Contains(line, "db "):
			db = line
		}
	}
	require.Containsf(t, app, sym.OK, "the running service is not marked ok: %q", app)
	require.Containsf(t, db, sym.Fail, "the stopped service is not marked failed: %q", db)
}

// TestACellTooWideForTheMeasureIsCutRatherThanPrinted.
//
// A table may be wider than the measure — one carrying a digest and a path
// legitimately needs 130 columns. One *cell* that is wider is a different thing:
// an unreachable target's error is a sentence, and left whole it makes a single
// row as long as the whole report. §5.4 says cells are truncated with an
// ellipsis; without this the helper that does it had no callers at all.
func TestACellTooWideForTheMeasureIsCutRatherThanPrinted(t *testing.T) {
	long := strings.Repeat("dial tcp 203.0.113.7:443: i/o timeout; ", 8)
	statuses := []ops.TargetStatus{
		{URL: "s3://backups/demo", Reachable: false, Error: long},
	}

	out := render(t, 100, statuses)
	for _, line := range strings.Split(out, "\n") {
		require.LessOrEqualf(t, ui.Width(line), ui.MaxContentWidth+ui.Gutter+len("s3://backups/demo"),
			"a single cell ran the row past any measure:\n%q", line)
	}
	require.Contains(t, out, "…", "the row was cut and does not say so")
	require.Contains(t, out, "dial tcp", "the beginning of the error was lost too")
}

// TestAValueAScriptSubstitutesIsNeverWrapped.
//
// An age public key is 62 characters and a narrow terminal is 60. Wrapped, the
// shell substitution that the documented invocation is built on captures a
// newline and produces a key `init --recovery-recipient` refuses — on a
// terminal, where an operator is most likely to be running it by hand.
//
// The measure governs prose. A value exists to be copied, and cutting it in
// half is not a smaller version of it.
func TestAValueAScriptSubstitutesIsNeverWrapped(t *testing.T) {
	const key = "age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q"

	for _, width := range []int{40, 60, 80, 100} {
		out := render(t, width, views.KeyPair{PublicKey: key, Path: "/root/k"})
		require.Equalf(t, key, strings.TrimRight(out, "\n"),
			"the key was reflowed at %d columns:\n%q", width, out)
	}
}

// The goldens draw two of the four ways a channel can be followed; the note
// is where the other two differ, and a dev machine is most often wrong about
// exactly these.
func TestFollowingNoteSaysWhenAndWhat(t *testing.T) {
	const ch = "oci://registry.example/demo/bundle:main"
	for _, tc := range []struct {
		f    ops.Following
		want string
	}{
		{ops.Following{Channel: ch}, "(not polled: update.check is off)"},
		{ops.Following{Channel: ch, Polled: true}, "(daily, stages only)"},
		{ops.Following{Channel: ch, Polled: true, Schedule: "*:0/15"}, "(on *:0/15, stages only)"},
		{ops.Following{Channel: ch, Polled: true, AutoApply: true}, "(daily, installs what it may)"},
		{
			ops.Following{Channel: ch, Polled: true, Schedule: "*:0/15", RandomizedDelay: domain.Duration(5 * time.Minute)},
			"(on *:0/15, random delay up to 5m0s, stages only)",
		},
	} {
		var b bytes.Buffer
		require.NoError(t, ui.Render(&b, ui.ModePlain, nil, ops.Status{Product: "demo", Following: &tc.f}))
		if got := flatten(b.String()); !strings.Contains(got, tc.want) {
			t.Errorf("following %+v drew %q, missing %q", tc.f, got, tc.want)
		}
	}
}

// RFC 0066: a target reached through proxies says so, and names them in the
// order they are tried.
func TestATargetListNamesItsProxies(t *testing.T) {
	out := flatten(render(t, 100, []ops.TargetStatus{{
		URL: "s3://fleet", Reachable: true, Backups: 1,
		Proxies: []string{"socks5h://127.0.0.1:1080", "socks5h://127.0.0.1:1081"},
	}}))
	require.Contains(t, out, "s3://fleet (through a proxy)")
	require.Contains(t, out, "s3://fleet goes through socks5h://127.0.0.1:1080, then socks5h://127.0.0.1:1081")
}

// A hybrid recipient is abbreviated in the table, where 1,959 characters is a
// line nobody compares, and an X25519 one is listed whole as before (RFC 0077
// log, E14). JSON carries both whole.
func TestTheRecipientsTableAbbreviatesAHybridKey(t *testing.T) {
	const x25519 = "age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q"
	hybrid := "age1pq1" + strings.Repeat("q", 1946) + "suffix"

	out := render(t, 100, []ports.Recipient{
		{PublicKey: x25519, Kind: ports.RecipientMachine},
		{PublicKey: hybrid, Kind: ports.RecipientRecovery},
	})
	require.Contains(t, out, x25519)
	require.Contains(t, out, domain.DisplayKey(hybrid))
	require.NotContains(t, out, hybrid[:100], "the table printed the hybrid key whole")
}
