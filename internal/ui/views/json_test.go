package views_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/views"
)

// The `--json` contract, pinned where the refactor could have moved it.
//
// Routing every report through one renderer meant giving four commands a named
// type in place of the `map[string]any` they built inline, because the registry
// dispatches on type and a map would claim every other map-shaped report in the
// program. Each conversion is a chance to rename a key, drop one, or add one —
// and `--json` is what scripts read, so a presentation refactor that moved it
// would be a breaking change wearing a refactor's clothes.
//
// Written as the literal object each command used to build. Comparing against
// the struct's own tags would only assert that the struct agrees with itself.

func TestVersionKeepsItsPublishedKeys(t *testing.T) {
	got := marshal(t, views.Version{
		Version:              "1.4.0",
		Commit:               "abc1234",
		Built:                "2026-08-11T00:00:00Z",
		SupportedAPIVersions: []string{"selfhost/v1alpha1"},
		ManagerRoots:         []views.ManagerRoot{{Suite: "mldsa87", ID: "faada7f4f7dec83d", Fingerprint: "faada7f4"}},
	})

	require.Equal(t, map[string]any{
		"version":                "1.4.0",
		"commit":                 "abc1234",
		"built":                  "2026-08-11T00:00:00Z",
		"supported_api_versions": []any{"selfhost/v1alpha1"},
		"manager_roots": []any{map[string]any{
			"suite": "mldsa87", "id": "faada7f4f7dec83d", "fingerprint": "faada7f4",
		}},
	}, got)
}

// TestVersionKeepsEveryKeyEvenWhenEmpty.
//
// The map this replaced had no omitempty, because it had no tags at all: a
// development build with no commit still answered `"commit": ""`. A struct is
// where omitempty gets added by habit, and `jq -e .commit` would start failing
// on exactly the builds a developer runs.
func TestVersionKeepsEveryKeyEvenWhenEmpty(t *testing.T) {
	got := marshal(t, views.Version{Version: "dev"})

	for _, key := range []string{"version", "commit", "built", "supported_api_versions", "manager_roots"} {
		require.Containsf(t, got, key, "%q disappeared when it was empty", key)
	}
}

// `version --check --json` is what a script reads to decide whether to
// upgrade, so its keys are a contract too (RFC 0046 §5.1).
func TestVersionCheckKeepsItsPublishedKeys(t *testing.T) {
	got := marshal(t, views.Version{Version: "0.11.0", Check: &ops.ManagerCheck{
		Running: "0.11.0", Newest: "0.12.0", URL: "https://github.com/morzecrew/morzer/releases/tag/v0.12.0",
		Outdated: true, Upgrade: "install.sh --version 0.12.0 --require-signature",
	}})

	require.Equal(t, map[string]any{
		"running":   "0.11.0",
		"newest":    "0.12.0",
		"url":       "https://github.com/morzecrew/morzer/releases/tag/v0.12.0",
		"dev_build": false,
		"outdated":  true,
		"supported": false,
		"upgrade":   "install.sh --version 0.12.0 --require-signature",
	}, got["check"])
}

// `self-update --json` reports what replaced what, and a script deciding
// whether to restart anything reads `updated` (RFC 0046 §5.3).
func TestSelfUpdateKeepsItsPublishedKeys(t *testing.T) {
	got := marshal(t, ops.ManagerUpdate{
		Path: "/usr/local/bin/morzer", From: "0.12.0", To: "0.13.0", Updated: true,
		URL:           "https://github.com/morzecrew/morzer/releases/tag/v0.13.0",
		Installations: []string{"demo"},
	})

	require.Equal(t, map[string]any{
		"path":          "/usr/local/bin/morzer",
		"from":          "0.12.0",
		"to":            "0.13.0",
		"dev_build":     false,
		"updated":       true,
		"url":           "https://github.com/morzecrew/morzer/releases/tag/v0.13.0",
		"installations": []any{"demo"},
	}, got)
}

func TestVerifiedKeepsItsPublishedKeys(t *testing.T) {
	version, err := domain.ParseVersion("1.4.0")
	require.NoError(t, err)

	got := marshal(t, views.Verified{
		Valid: true, Name: "demo", VersionInfo: version,
		Digest: "sha256:abc", RenderCheck: true,
	})

	require.Equal(t, map[string]any{
		"valid":        true,
		"name":         "demo",
		"version":      "1.4.0",
		"digest":       "sha256:abc",
		"render_check": true,
	}, got)
}

func TestBuiltKeepsItsPublishedKeys(t *testing.T) {
	version, err := domain.ParseVersion("1.4.0")
	require.NoError(t, err)

	got := marshal(t, views.Built{
		Root: "/opt/demo/releases/1.4.0", VersionInfo: version,
		Digest: "sha256:abc", Name: "demo",
	})

	// Name is new to the rendering and deliberately absent here: it was not
	// in the map, and a refactor does not get to add a key either.
	require.Equal(t, map[string]any{
		"root":    "/opt/demo/releases/1.4.0",
		"version": "1.4.0",
		"digest":  "sha256:abc",
	}, got)
}

func TestKeyPairKeepsItsPublishedKeys(t *testing.T) {
	got := marshal(t, views.KeyPair{PublicKey: "age1abc", Path: "/root/demo-recovery.key", Suite: "age-x25519"})

	require.Equal(t, map[string]any{
		"public_key": "age1abc",
		"path":       "/root/demo-recovery.key",
		"suite":      "age-x25519",
	}, got)
}

// TestVerboseIsInvisibleToJSON.
//
// `--verbose` selects a second view of the same report. The wrapper embeds the
// report, so its fields are promoted and the encoding is unchanged — which is
// the whole reason it is a wrapper rather than a field. If it ever stops being
// embedded, `doctor --json --verbose` grows a nesting level and every script
// reading `.data.results` breaks.
func TestVerboseIsInvisibleToJSON(t *testing.T) {
	report, ok := doctorFixtures()[1].value.(ops.DoctorReport)
	require.True(t, ok, "the mixed fixture is no longer a DoctorReport")

	plain, err := json.Marshal(report)
	require.NoError(t, err)
	wrapped, err := json.Marshal(views.Verbose{DoctorReport: report})
	require.NoError(t, err)

	require.JSONEq(t, string(plain), string(wrapped))
}

// TestDescribedConfigIsInvisibleToJSON: `config list --describe` is a second
// view of the same report, embedded as Verbose embeds it, so `--json` is the
// same document whether or not it was asked for.
func TestDescribedConfigIsInvisibleToJSON(t *testing.T) {
	plain, err := json.Marshal(configReport())
	require.NoError(t, err)
	wrapped, err := json.Marshal(views.DescribedConfig{ConfigReport: configReport()})
	require.NoError(t, err)

	require.JSONEq(t, string(plain), string(wrapped))
}

// TestTheListingIsOneArrayWhicheverViewDrewIt.
//
// `--status` selects a second view of the same listing, the way `--verbose`
// does above, and for the same reason: whether an operator asked for a Docker
// call is a presentation choice, and a flag inside the report would travel
// through the lifecycle layer into the machine contract. A named slice type
// encodes exactly as its slice does, so `morzer ls --json` is one array either
// way -- with a `services` key per row when it was asked for and none when it
// was not.
func TestTheListingIsOneArrayWhicheverViewDrewIt(t *testing.T) {
	five := 5
	entries := []ops.InstallationEntry{
		{Product: "demo", Path: "/etc/demo", SchemaVersion: 5, Units: &five},
	}

	plain, err := json.Marshal(entries)
	require.NoError(t, err)
	wrapped, err := json.Marshal(views.WithServices(entries))
	require.NoError(t, err)

	require.JSONEq(t, string(plain), string(wrapped))
	require.Equal(t, byte('['), plain[0],
		"the listing stopped being an array, so every `jq '.data[]'` reading it breaks")
}

// TestAnUnreadableRowCarriesNothingItCouldNotRead is decision 5c in the
// contract rather than in the table.
//
// A consumer that sees `schema_version` believes this manager read it. On a row
// whose whole point is that it could not, every interpreted key has to be
// absent -- not zero, absent, because `"mode": ""` is a claim about the mode.
func TestAnUnreadableRowCarriesNothingItCouldNotRead(t *testing.T) {
	five := 5
	got := marshal(t, ops.InstallationEntry{
		Product: "legacy", Path: "/etc/legacy", Units: &five,
		Problem: "installation was written by a newer manager",
	})

	require.Equal(t, map[string]any{
		"product": "legacy",
		"path":    "/etc/legacy",
		"units":   float64(5),
		"problem": "installation was written by a newer manager",
	}, got)
}

// `ls --json` names the id under the key `status --json` does, so a script
// driving several installations reads it from one listing (#861).
func TestAListedInstallationCarriesItsIDUnderStatussKey(t *testing.T) {
	const id = "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG"
	listed := marshal(t, ops.InstallationEntry{Product: "demo", InstallationID: id, Path: "/etc/demo"})
	status := marshal(t, ops.Status{Product: "demo", InstallationID: id})

	require.Equal(t, id, listed["installation_id"])
	require.Equal(t, status["installation_id"], listed["installation_id"])
}

// The table's id is what `restore --confirm` is typed from, so no width cuts
// it short: a terminal too narrow for it overflows instead (#861).
func TestTheListingNeverCutsAnIDShort(t *testing.T) {
	const id = "inst_01K2Z9QW8ERT6YH3VXNBM5CDFG"
	five := 5
	entries := []ops.InstallationEntry{{
		Product: "demo", InstallationID: id, Path: "/etc/demo", Release: domain.MustParseVersion("1.4.0"),
		Units: &five, Services: &ops.ServiceCounts{Running: 3, Total: 3},
		Stopped: &domain.Stop{At: domain.NewTime(time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC))},
	}}
	for _, width := range []int{25, 40, 60, 80} {
		require.Contains(t, render(t, width, views.WithServices(entries)), id, "at %d columns", width)
		require.Contains(t, render(t, width, entries), id, "at %d columns", width)
	}
}

// TestAUnitCountNobodyReadIsNullRatherThanZero.
//
// Zero units is a real and supported answer -- `init --install-units=false`
// produces it -- so a supervisor that could not be read must not encode as one.
// `null` is the only spelling a consumer cannot mistake for a count, and the
// key stays present so `jq -e .units` still distinguishes it from a field that
// was dropped.
func TestAUnitCountNobodyReadIsNullRatherThanZero(t *testing.T) {
	got := marshal(t, ops.InstallationEntry{Product: "demo", Path: "/etc/demo"})

	require.Contains(t, got, "units")
	require.Nil(t, got["units"])

	none := 0
	deliberate := marshal(t, ops.InstallationEntry{
		Product: "demo", Path: "/etc/demo", Units: &none,
	})
	require.Equal(t, float64(0), deliberate["units"],
		"an installation that manages no units stopped being distinguishable "+
			"from one whose supervisor could not be read")
}

// TestABackupRefKeepsItsPublishedKeys is `backup list --json`: RFC 0081
// decision 13 adds `logical_size`, and only for a backup that compressed
// something, so an older backup's object is what it always was.
func TestABackupRefKeepsItsPublishedKeys(t *testing.T) {
	at := domain.NewTime(time.Date(2026, 12, 6, 3, 0, 0, 0, time.UTC))
	require.Equal(t, map[string]any{
		"id": "20261206T030000Z", "path": "/b/20261206T030000Z", "at": "2026-12-06T03:00:00Z",
		"size": float64(3_904_391), "logical_size": float64(185_816_064),
	}, marshal(t, ports.BackupRef{
		ID: "20261206T030000Z", Path: "/b/20261206T030000Z", At: at, Size: 3_904_391, LogicalSize: 185_816_064,
	}))
	require.Equal(t, map[string]any{
		"id": "20261105T030000Z", "at": "2026-12-06T03:00:00Z", "size": float64(1_048_576),
	}, marshal(t, ports.BackupRef{ID: "20261105T030000Z", At: at, Size: 1_048_576}))
}

func marshal(t *testing.T, v any) map[string]any {
	t.Helper()

	b, err := json.Marshal(v)
	require.NoError(t, err)

	var got map[string]any
	require.NoError(t, json.Unmarshal(b, &got))
	return got
}

// TestPushedKeepsTheKeysRFC0039Publishes. New rather than converted, so the
// literal is the RFC's list (§5.4) plus `dry_run` (.telltale/logs/release-push.md, U6),
// and a channel that moved carries no `error` key at all.
func TestPushedKeepsTheKeysRFC0039Publishes(t *testing.T) {
	version, err := domain.ParseVersion("1.3.0")
	require.NoError(t, err)

	got := marshal(t, views.Pushed{
		Name: "demo", VersionInfo: version,
		Reference:      "registry.example/demo/bundle:1.3.0",
		ManifestDigest: "sha256:5f1c", ContentDigest: "sha256:bcca",
		Published: true,
		Channels: []views.PushedChannel{
			{Name: "stable", Moved: true},
			{Name: "edge", Error: "cannot reach registry.example/demo/bundle:edge"},
		},
	})

	require.Equal(t, map[string]any{
		"version":         "1.3.0",
		"reference":       "registry.example/demo/bundle:1.3.0",
		"manifest_digest": "sha256:5f1c",
		"content_digest":  "sha256:bcca",
		"published":       true,
		"dry_run":         false,
		"channels": []any{
			map[string]any{"name": "stable", "moved": true},
			map[string]any{"name": "edge", "moved": false, "error": "cannot reach registry.example/demo/bundle:edge"},
		},
	}, got)
}
