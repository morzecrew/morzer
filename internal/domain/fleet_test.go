package domain_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// The fleet row is a published ABI (RFC 0026 §3.1), and these are the
// properties a reader on somebody else's laptop depends on.
//
// They are asserted rather than reviewed because the payload's mistakes are the
// quiet kind: a field that reads as a finding when it is an absence, a key
// built from a string nobody checked, a bound sentence that drifts away from
// the decision it exists to carry.

func fleetInstallation() domain.Installation {
	return domain.Installation{
		ID:      "op_01K2Z9QW8ERT6YH3VXNBM5CDFG",
		Product: "demo",
		Signing: domain.Signing{PublicKey: "RWQf6L?RANDOMLOOKINGKEY"},
	}
}

// Every row says what it is not.
//
// The bound is the one field that cannot be inferred from the others, and it
// carries decision 6b into the artifact: the key a row names is part of the
// row's claim, so checking a signature against it establishes nothing about who
// published. A reader that found the file without the RFC has only this
// sentence to go on.
func TestEveryRowCarriesTheBound(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
	})

	require.Equal(t, domain.FleetBound, row.Bound)
	assert.Contains(t, strings.ToLower(row.Bound), "roster",
		"the bound does not name what a reader should anchor in instead")
	assert.Contains(t, strings.ToLower(row.Bound), "not who published",
		"the bound does not say what a signature over a row fails to prove")
}

// A count that could not be taken is absent, not zero.
//
// The failure this guards is specific and would be invisible in review: a fleet
// screen showing `0/0 running` for a machine whose daemon refused the
// connection reads exactly like a machine whose services are all down. One is
// the row an operator scrolls past; the other is the row they are looking for.
func TestACountThatCouldNotBeTakenIsAbsent(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
		Health: domain.FleetHealth{
			Problem: "cannot reach the container runtime",
		},
		Drift: domain.FleetDrift{Problem: "no release is installed"},
	})

	require.Nil(t, row.Health.Services)
	require.Nil(t, row.Health.Running)
	require.Nil(t, row.Drift.Targets)

	body, err := json.Marshal(row)
	require.NoError(t, err)

	// null in the JSON, not 0 and not absent. A consumer reading
	// `.health.running` gets an unambiguous "no answer" rather than a
	// number nobody measured.
	assert.Contains(t, string(body), `"running":null`)
	assert.Contains(t, string(body), `"services":null`)
	assert.Contains(t, string(body), `"targets":null`)
}

// Zero really is zero when it was measured.
//
// The other half of the pointer, and the one that makes the test above mean
// something: a deployment with nothing running must publish that as a fact.
func TestAMeasuredZeroIsPublishedAsZero(t *testing.T) {
	none, three := 0, 3
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
		Health:       domain.FleetHealth{Services: &three, Running: &none},
	})

	body, err := json.Marshal(row)
	require.NoError(t, err)
	assert.Contains(t, string(body), `"running":0`)
	assert.Contains(t, string(body), `"services":3`)
}

// The row does not share memory with whatever built it.
//
// These constructors are value-to-value, and a shared pointer is that promise
// being false in the one case nobody tests -- a publisher that reuses its
// health struct across two installations would rewrite a document it had
// already built.
func TestARowDoesNotAliasItsInputs(t *testing.T) {
	running := 2
	in := domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
		Health:       domain.FleetHealth{Running: &running},
	}
	row := domain.NewFleetRow(in)

	running = 99

	require.NotNil(t, row.Health.Running)
	assert.Equal(t, 2, *row.Health.Running)
}

// The attestation bounds are copied with the block (RFC 0082 decision 14): a
// caller editing its counts does not edit a row built from them, and a row read
// back does not share them with the row it came from.
func TestTheAttestationBoundsAreACopy(t *testing.T) {
	kept := 500
	in := &domain.FleetBackup{Attestations: &domain.FleetAttestations{Kept: &kept}}
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(), PublishedAt: at("2026-08-13T10:00:00Z"), Backup: in,
	})
	read := row.Bounded()

	kept = 1
	in.Attestations.KeptRemote = &kept
	require.NotNil(t, row.Backup.Attestations)
	assert.Equal(t, 500, *row.Backup.Attestations.Kept, "the row shares a count with what built it")
	assert.Nil(t, row.Backup.Attestations.KeptRemote, "the row shares the object with what built it")

	*row.Backup.Attestations.Kept = 2
	assert.Equal(t, 500, *read.Backup.Attestations.Kept, "a row read back shares the bounds with the row it came from")
}

// Free text is bounded, because a row travels to a shared bucket.
//
// The text is the manager's own today. That is exactly the argument for
// bounding it now: the same reasoning left an attestation carrying a hook's
// unbounded stderr until RFC 0025 §10 caught it, and a row is read in
// terminals and web views by people who did not write it.
func TestFreeTextInARowIsBounded(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
		Health:       domain.FleetHealth{Problem: strings.Repeat("x", 5000)},
		LastOperation: &domain.FleetOperation{
			ID:      "op_1",
			Kind:    "update",
			Outcome: "failed\x1b[2Jcleared your screen",
			At:      at("2026-08-13T09:00:00Z"),
		},
	})

	assert.LessOrEqual(t, len(row.Health.Problem), domain.MaxAttestedText+len("… [truncated]"))
	require.NotNil(t, row.LastOperation)
	assert.NotContains(t, row.LastOperation.Outcome, "\x1b",
		"an escape sequence reached a document that is read in terminals")
}

// A row read from a target is bounded as one written here is: whoever can write
// to the bucket chose every field of it.
func TestARowReadBackIsBoundedWhole(t *testing.T) {
	row := domain.FleetRow{
		Version: "1.2.0", Staged: "1.3.0\x1b[2J",
		Sync: &domain.FleetSync{Pending: []string{"name\x1b[2J"}},
	}.Bounded()
	assert.NotContains(t, row.Staged, "\x1b", "an escape sequence survived in staged")
	require.NotNil(t, row.Sync)
	assert.NotContains(t, row.Sync.Pending[0], "\x1b", "an escape sequence survived in sync.pending")
}

// An age recipient is bounded by the longest suite's, in both directions
// (RFC 0077 P1): a hybrid key is 1,959 bytes, and a row that cut it would name
// a recipient nobody can encrypt to. Every other field keeps the common bound.
func TestAnAgeRecipientIsBoundedByTheLongestSuite(t *testing.T) {
	// The length age v1.3.2 gives a hybrid recipient; agecrypt's tests
	// hold MaxAgeRecipient to every suite's.
	whole := "age1pq1" + strings.Repeat("q", 1959-len("age1pq1"))
	over := whole + "q"

	for name, bound := range map[string]func(key string) domain.FleetRow{
		"written": func(key string) domain.FleetRow {
			inst := fleetInstallation()
			inst.Signing.PublicKey = key
			return domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, AgeRecipient: key})
		},
		"read back": func(key string) domain.FleetRow {
			return domain.FleetRow{AgeRecipient: key, SigningKey: key}.Bounded()
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, whole, bound(whole).AgeRecipient, "a key of the longest suite was cut")
			cut := bound(over)
			assert.True(t, strings.HasSuffix(cut.AgeRecipient, "… [truncated]"),
				"a recipient past the bound was not marked as cut")
			assert.LessOrEqual(t, len(cut.SigningKey), domain.MaxAttestedText+len("… [truncated]"),
				"the signing key took the recipient's bound")
		})
	}
}

// The pending values come back as a copy: a caller that edits them must not
// edit the installation it read.
func TestPendingParametersAreACopy(t *testing.T) {
	inst := domain.Installation{Pending: &domain.PendingValues{Parameters: map[string]string{"a": "1"}}}
	inst.PendingParameters()["a"] = "2"
	assert.Equal(t, "1", inst.Pending.Parameters["a"])
	assert.Nil(t, domain.Installation{}.PendingParameters())
}

// The key is built from checked components, in both directions.
func TestTheKeyRefusesWhatItWouldNotHaveWritten(t *testing.T) {
	key, err := domain.FleetKey("demo", "op_01K2Z9QW8ERT6YH3VXNBM5CDFG")
	require.NoError(t, err)
	assert.Equal(t, "fleet/demo/op_01K2Z9QW8ERT6YH3VXNBM5CDFG/status.json", key)

	// Both halves come out of installation.yaml, which an operator can
	// edit, and the result names an object on a bucket several machines
	// write to -- so one installation must not be able to choose what
	// another's row is called.
	for _, tc := range []struct{ product, id string }{
		{"../..", "op_1"},
		{"demo", "../../etc/passwd"},
		{"demo", ""},
		{"", "op_1"},
		{"demo", "."},
		{"demo", ".."},
		{"demo", ".hidden"},
		{"demo", "op_1/nested"},
		{"demo", strings.Repeat("a", 200)},
	} {
		_, err := domain.FleetKey(tc.product, tc.id)
		assert.Errorf(t, err, "FleetKey(%q, %q) was accepted", tc.product, tc.id)
	}
}

// Parsing a key back is the same check, so a listing cannot smuggle one in.
//
// `fleet ls` reads these out of somebody else's bucket. A key it accepts is a
// key it then fetches, so the parse has to refuse everything the writer would
// have refused -- and refuse it by rebuilding rather than by a second
// hand-written rule that could drift from the first.
func TestParsingAKeyRefusesWhatWritingOneWould(t *testing.T) {
	product, id, err := domain.ParseFleetKey("fleet/demo/op_01K2Z9/status.json")
	require.NoError(t, err)
	assert.Equal(t, "demo", product)
	assert.Equal(t, "op_01K2Z9", id)

	for _, key := range []string{
		"fleet/../../etc/passwd",
		"fleet/demo/op_1/nested/status.json",
		"fleet/demo/status.json",
		"fleet/demo/op_1/status.json.minisig",
		"attestations/demo/op_1/status.json",
		"fleet/demo/.hidden/status.json",
		"",
	} {
		_, _, err := domain.ParseFleetKey(key)
		assert.Errorf(t, err, "ParseFleetKey(%q) was accepted", key)
	}
}

// A row from a newer manager is refused whole, not read in part.
//
// The same rule LoadInstallation applies to a future installation, and for the
// same reason: the fields this manager recognises inside a document it does not
// understand make a row that looks complete. A fleet screen presenting that as
// fact is worse than one saying it cannot read the row.
func TestARowFromANewerManagerIsRefusedWhole(t *testing.T) {
	row := domain.FleetRow{
		Schema:         domain.FleetReadSchema + 1,
		Product:        "demo",
		InstallationID: "op_1",
		PublishedAt:    at("2026-08-13T10:00:00Z"),
	}

	err := row.Validate()
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "newer manager")
}

// A row with no publish time is refused, because the alternative is worse.
//
// Staleness is computed from that field. A row without one has no age, and a
// reader that defaulted it to now would show the least trustworthy row in the
// fleet as the freshest.
func TestARowWithNoPublishTimeIsRefused(t *testing.T) {
	row := domain.FleetRow{
		Schema:         domain.FleetSchemaVersion,
		Product:        "demo",
		InstallationID: "op_1",
	}
	require.Error(t, row.Validate())
}

// Schema 9's `signing_keys`, display only, keeps each key that parses, the
// first of its suite, and drops the rest, which bounds each at its suite's
// length.
func TestARowOfSchema9BoundsItsSigningKeys(t *testing.T) {
	pq := "mldsa65:" + base64.StdEncoding.EncodeToString(make([]byte, domain.MLDSA65PublicKeySize))
	other := "mldsa65:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, domain.MLDSA65PublicKeySize))
	row := domain.FleetRow{
		Schema:         9,
		Product:        "demo",
		InstallationID: "op_1",
		PublishedAt:    at("2026-08-13T10:00:00Z"),
		SigningKeys:    []string{"minisign-ed25519:" + fixtureKey, pq, other, "mldsa65:\u001b[2J", "garbage"},
	}
	require.NoError(t, row.Validate())
	assert.Equal(t, []string{fixtureKey, pq}, row.Bounded().SigningKeys)
}

func TestARowThisManagerWroteValidates(t *testing.T) {
	row := domain.NewFleetRow(domain.FleetRowInputs{
		Installation: fleetInstallation(),
		PublishedAt:  at("2026-08-13T10:00:00Z"),
	})
	require.NoError(t, row.Validate())
}

// Staleness, including the two edges that decide whether a fleet screen
// flickers.
func TestStaleness(t *testing.T) {
	now := at("2026-08-13T12:00:00Z").Time
	row := func(published string) domain.FleetRow {
		return domain.FleetRow{PublishedAt: at(published)}
	}

	// Exactly at the threshold is not yet stale: an hourly publisher read
	// against a one-hour threshold would otherwise alternate on scheduler
	// jitter alone.
	assert.False(t, row("2026-08-13T11:00:00Z").Stale(now, time.Hour))
	assert.True(t, row("2026-08-13T10:59:59Z").Stale(now, time.Hour))

	// No threshold means nothing is stale, which is what a reader that was
	// not asked to judge should conclude.
	assert.False(t, row("2020-01-01T00:00:00Z").Stale(now, 0))

	// A row from the future keeps its negative age rather than being
	// clamped: a machine with a wrong clock is a finding, and zero would
	// present it as having published this instant.
	assert.Negative(t, row("2026-08-13T13:00:00Z").Age(now))
}

// A row says how often its machine publishes and fetches, as the timers it
// wrote run them, so an authority can tell how stale it may be (#470). The
// default is stated rather than left absent, which would read as unknown.
func TestARowSaysHowOftenItsMachinePublishesAndFetches(t *testing.T) {
	inst := fleetInstallation()
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "s3://fleet/backups"}}
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Equal(t, "*-*-* *:00:00", row.FleetSchedule, "an unset schedule is the hourly default")
	assert.Nil(t, row.Sync, "a machine that follows no authority has no sync block")

	inst.Policy.FleetSchedule = "*:0/15"
	inst.Sync = domain.SyncConfig{Target: "s3://fleet/state", Interval: "2m"}
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Equal(t, "*:0/15", row.FleetSchedule)
	require.NotNil(t, row.Sync)
	assert.Equal(t, "2m0s", row.Sync.Interval)

	inst.Sync.Interval = ""
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Equal(t, "15m0s", row.Sync.Interval, "an unset interval is the default the timer runs")

	// Both timers run whole seconds, so the row says what runs (#473).
	inst.Sync.Interval = "1m500ms"
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Equal(t, "1m0s", row.Sync.Interval, "the row claimed a fraction the timer drops")

	// A hint is named and its state given, never its strings (#482).
	assert.Equal(t, domain.HintOff, row.Sync.HintState, "a machine with no hint did not say so")
	inst.Sync.Hint = "_morzer.example.org"
	inst.Sync.HintSeen = &domain.SyncHint{Digest: "d1g3st", Changed: at("2026-08-13T09:30:00Z"),
		State: domain.HintUnreadable, Since: at("2026-08-13T09:50:00Z")}
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Equal(t, domain.HintUnreadable, row.Sync.HintState)
	assert.Equal(t, at("2026-08-13T09:30:00Z"), row.Sync.LastHint)
	raw, err := json.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "d1g3st", "the row published the hint's digest")
	// No host names on a row, as the proxy's address is withheld (#472).
	assert.NotContains(t, string(raw), "example.org", "the row published the hint's DNS name")
	inst.Sync.Hint, inst.Sync.HintSeen = "", nil

	// No target, no fleet timer: a row published by hand claims no
	// cadence (#473).
	inst.Backup.Targets = nil
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.Empty(t, row.FleetSchedule, "a machine with no fleet timer claimed a schedule")

	// A git sync.target runs the fleet timer with no backup target, and the
	// row says so (RFC 0069 decision 8).
	inst.Sync.Target = "git+https://git.example.invalid/acme/fleet.git"
	row = domain.NewFleetRow(domain.FleetRowInputs{Installation: inst, PublishedAt: at("2026-08-13T10:00:00Z")})
	assert.NotEmpty(t, row.FleetSchedule, "a machine whose git sync.target runs the fleet timer claimed no schedule")
}

// A key in a human line is whole when an operator can compare it by eye, as an
// X25519 key's 62 characters are, and abbreviated when not, as a hybrid key's
// 1,959 are (RFC 0077 log, E14).
func TestDisplayKeyAbbreviatesOnlyWhatNobodyReadsWhole(t *testing.T) {
	const x25519 = "age14zamz0thlnq8atx3t3lanyx2hfl0tdvpphtrfyad4m6fjxcmhgpsvqu82q"
	assert.Equal(t, x25519, domain.DisplayKey(x25519))

	hybrid := "age1pq1" + strings.Repeat("q", 1946) + "suffix"
	shown := domain.DisplayKey(hybrid)
	assert.Equal(t, "age1pq1qqqqq…suffix", shown)
}

// A heartbeat that is not a duration stays one when the row is bounded for
// display, so removing a control character cannot make it one.
func TestBoundingCannotMakeAHeartbeatOfText(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	row := domain.FleetRow{PublishedAt: domain.NewTime(now.Add(-30 * time.Hour))}

	row.Heartbeat = "48\x1bh"
	assert.True(t, row.Bounded().Stale(now, 24*time.Hour), "an escape removed made a heartbeat")
	assert.Empty(t, row.Bounded().Heartbeat)

	row.Heartbeat = "48h"
	assert.False(t, row.Bounded().Stale(now, 24*time.Hour))
	assert.Equal(t, "48h0m0s", row.Bounded().Heartbeat)
}

// A row read back keeps the first of each suite it knows in
// `sync.authority_keys`, its key id bounded, and drops the rest (#774).
func TestARowBoundsTheSuitesItsAuthorityIsPinnedBy(t *testing.T) {
	row := domain.FleetRow{
		Schema: 9, Product: "demo", InstallationID: "op_1", PublishedAt: at("2026-08-13T10:00:00Z"),
		Sync: &domain.FleetSync{AuthorityKeys: []domain.FleetAuthorityKey{
			{Suite: "minisign-ed25519", KeyID: "E7620F1842B4E81F"},
			{Suite: "mldsa65", KeyID: "0123\u001b[2J"},
			{Suite: "mldsa65", KeyID: "second"},
			{Suite: "rot13", KeyID: "x"},
		}},
	}
	require.NoError(t, row.Validate())
	got := row.Bounded().Sync.AuthorityKeys
	require.Len(t, got, 2)
	assert.Equal(t, domain.FleetAuthorityKey{Suite: "minisign-ed25519", KeyID: "E7620F1842B4E81F"}, got[0])
	assert.Equal(t, "mldsa65", got[1].Suite)
	assert.NotContains(t, got[1].KeyID, "\u001b")
}

// Schema 11's sync.manager is written only for an authority that states 11, and
// left out of an older row without holding it back (spec 0089 row 24).
func TestTheRowSaysWhatBecameOfANamedMorzer(t *testing.T) {
	inst := statedInstallation(11)
	inst.Sync.Manager = &domain.SyncManager{
		Serial: 41, Version: "0.32.0", State: domain.ManagerRefused, Class: domain.ManagerProofFailed,
		Cause: "a cause", Message: "the installation other cannot be read", At: at("2026-08-13T10:00:00Z"),
	}
	row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
	assert.Equal(t, 11, row.Schema)
	assert.Equal(t, &domain.FleetSyncManager{
		Serial: 41, Version: "0.32.0", State: "refused", Class: "proof", Cause: "a cause", At: at("2026-08-13T10:00:00Z"),
	}, row.Sync.Manager)
	body, err := json.Marshal(row)
	require.NoError(t, err)
	assert.NotContains(t, string(body), "cannot be read", "the message stays on the machine")

	for stated, want := range map[int]int{0: 8, 9: 9, 10: 10} {
		t.Run(fmt.Sprintf("the authority states %d", stated), func(t *testing.T) {
			inst := statedInstallation(stated)
			inst.Sync.Manager = &domain.SyncManager{Serial: 41, Version: "0.32.0", State: domain.ManagerUpdated}
			row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
			assert.Equal(t, want, row.Schema)
			assert.Nil(t, row.Sync.Manager)
			assert.Empty(t, inst.FleetRowSchema("").Needs)
		})
	}

	read := domain.FleetRow{Schema: 11, Product: "demo", InstallationID: "inst_1", PublishedAt: at("2026-08-13T10:00:00Z"),
		Sync: &domain.FleetSync{Manager: &domain.FleetSyncManager{Version: "0.32.0\x1b[2J", State: "pending", Cause: "locked", Serial: 2}}}
	require.NoError(t, read.Validate())
	got := read.Bounded().Sync.Manager
	assert.NotContains(t, got.Version, "\x1b")
	assert.Equal(t, "locked", got.Cause)
	assert.EqualValues(t, 2, got.Serial)
}
