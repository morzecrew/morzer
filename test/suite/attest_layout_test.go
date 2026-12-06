package suite

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0082 P1: each installation's statements under a prefix of their own,
// both layouts read on a target not marked prefix-only, and the prefix alone on
// one that is.

// attestationStore is a target a test can arrange and inspect by key, relative
// to the target's root, whichever adapter holds it.
type attestationStore struct {
	name string
	put  func(t *testing.T, key string, data []byte)
	del  func(t *testing.T, key string)
	get  func(key string) ([]byte, bool)
	keys func(t *testing.T) []string
}

// onFakeTarget gives h's installation one in-memory target, marked prefix-only
// when marked is set.
func onFakeTarget(t *testing.T, h *harness, marked bool) (domain.Installation, *fakes.BackupTarget, attestationStore) {
	t.Helper()
	fake := fakes.NewBackupTarget()
	h.Deps.Targets, h.Deps.Objects = fake, fake
	inst := signingInstallation(t, h)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "memory:///offsite", PrefixOnly: marked}}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	const root = "offsite/"
	return inst, fake, attestationStore{
		name: "memory",
		put:  func(_ *testing.T, key string, data []byte) { fake.SetObject(root+key, data) },
		del: func(t *testing.T, key string) {
			ref, err := ports.TargetURL("memory:///offsite")
			require.NoError(t, err)
			require.NoError(t, fake.DeleteObject(context.Background(), ref, key))
		},
		get: func(key string) ([]byte, bool) { return fake.Object(root + key) },
		keys: func(*testing.T) []string {
			var out []string
			for _, key := range fake.Objects() {
				if rel, ok := strings.CutPrefix(key, root); ok {
					out = append(out, rel)
				}
			}
			return out
		},
	}
}

// onDirectoryTarget is onFakeTarget through the production registry and a
// file:// target.
func onDirectoryTarget(t *testing.T, h *harness, marked bool) (domain.Installation, attestationStore) {
	t.Helper()
	inst, offsite := h.withAttestationTarget(t)
	inst.Backup.Targets[0].PrefixOnly = marked
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	return inst, attestationStore{
		name: "file",
		put: func(t *testing.T, key string, data []byte) {
			file := filepath.Join(offsite, filepath.FromSlash(key))
			require.NoError(t, os.MkdirAll(filepath.Dir(file), 0o755))
			require.NoError(t, os.WriteFile(file, data, 0o644))
		},
		del: func(t *testing.T, key string) {
			require.NoError(t, os.Remove(filepath.Join(offsite, filepath.FromSlash(key))))
		},
		get: func(key string) ([]byte, bool) {
			data, err := os.ReadFile(filepath.Join(offsite, filepath.FromSlash(key)))
			return data, err == nil
		},
		keys: func(t *testing.T) []string {
			var out []string
			err := filepath.WalkDir(offsite, func(file string, e os.DirEntry, err error) error {
				if err != nil || e.IsDir() {
					return err
				}
				rel, err := filepath.Rel(offsite, file)
				out = append(out, filepath.ToSlash(rel))
				return err
			})
			if !os.IsNotExist(err) {
				require.NoError(t, err)
			}
			return out
		},
	}
}

// ownPrefix is where the harness installation's statements go.
func ownPrefix(t *testing.T, inst domain.Installation) string {
	t.Helper()
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	require.NoError(t, err)
	return prefix
}

// localNames are the base names of the statements on this machine, and of
// their signatures.
func localNames(t *testing.T, h *harness) []string {
	t.Helper()
	var out []string
	for _, file := range statementsOnDisk(t, h) {
		out = append(out, filepath.Base(file))
		if _, err := os.Stat(file + ".minisig"); err == nil {
			out = append(out, filepath.Base(file)+".minisig")
		}
	}
	return out
}

// pushFlat puts every local statement and signature at the flat key an older
// manager pushed it to, and returns those keys.
func pushFlat(t *testing.T, h *harness, store attestationStore) []string {
	t.Helper()
	var keys []string
	for _, name := range localNames(t, h) {
		data, err := os.ReadFile(filepath.Join(h.Paths.AttestationsDir(), name))
		require.NoError(t, err)
		key := path.Join(domain.AttestationsPrefix, name)
		store.put(t, key, data)
		keys = append(keys, key)
	}
	return keys
}

// attestedWithoutTarget files n statements while inst has no target, so none
// left the machine, then gives the target back.
func attestedWithoutTarget(t *testing.T, h *harness, inst domain.Installation, n int) {
	t.Helper()
	bare := inst
	bare.Backup.Targets = nil
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), bare))
	for range n {
		applyOnce(t, h)
	}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
}

func pushedCheck(t *testing.T, h *harness) checkResult {
	t.Helper()
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	return findCheck(t, report, "backup.attestations-pushed")
}

func underPrefix(keys []string, prefix string) []string {
	var out []string
	for _, key := range keys {
		if strings.HasPrefix(key, prefix+"/") {
			out = append(out, strings.TrimPrefix(key, prefix+"/"))
		}
	}
	return out
}

func flatKeys(keys []string) []string {
	var out []string
	for _, key := range keys {
		if rest, ok := strings.CutPrefix(key, domain.AttestationsPrefix+"/"); ok && !strings.Contains(rest, "/") {
			out = append(out, key)
		}
	}
	return out
}

// TestAStatementLandsUnderItsInstallationsPrefix. The statement and its
// signature go under attestations/<product>/<installation-id>/ and nowhere
// else (decision 1), from an operation and from `attest push`, on both kinds of
// target.
func TestAStatementLandsUnderItsInstallationsPrefix(t *testing.T) {
	for _, marked := range []bool{false, true} {
		t.Run(fmt.Sprintf("prefix-only %t", marked), func(t *testing.T) {
			h := verifyHarness(t)
			inst, store := onDirectoryTarget(t, h, marked)
			applyOnce(t, h)
			attestedWithoutTarget(t, h, inst, 1)
			_, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
			require.NoError(t, err)

			keys := store.keys(t)
			assert.ElementsMatch(t, localNames(t, h), underPrefix(keys, ownPrefix(t, inst)))
			assert.Len(t, localNames(t, h), 4, "two statements, each with its signature")
			assert.Empty(t, flatKeys(keys), "a statement was written flat as well")
		})
	}
}

// TestAnInstallationWhoseIdIsNotOneSegmentPushesNothing. The prefix is
// refused before a key is built from it, and the operation still succeeds,
// warning (RFC 0025 decision 6).
func TestAnInstallationWhoseIdIsNotOneSegmentPushesNothing(t *testing.T) {
	h := verifyHarness(t)
	inst, fake, _ := onFakeTarget(t, h, false)
	inst.ID = "inst_01A/../inst_01B"
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	var warned []string
	h.Deps.Bus.SubscribeFunc(func(e events.Event) {
		if e.Level == events.LevelWarn {
			warned = append(warned, e.Message)
		}
	})
	applyOnce(t, h)

	assert.Empty(t, fake.Objects(), "a key was built from an id that is not one path segment")
	assert.True(t, slices.ContainsFunc(warned, func(m string) bool { return strings.Contains(m, "one path segment") }),
		"the refusal was not reported: %q", warned)
	_, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err, "attest push wrote under a prefix it should have refused")
}

// TestANeighbourWhoseIdExtendsOursHoldsNothingOfOurs. Every adapter lists by
// string, so a listing of inst_X returns inst_X2's keys too (RFC 0082 §3.3).
// A statement only inst_X2's prefix holds, under the very name of ours, is
// still missing from ours.
func TestANeighbourWhoseIdExtendsOursHoldsNothingOfOurs(t *testing.T) {
	for _, marked := range []bool{false, true} {
		for _, adapter := range []string{"memory", "file"} {
			t.Run(fmt.Sprintf("%s prefix-only %t", adapter, marked), func(t *testing.T) {
				h := verifyHarness(t)
				var inst domain.Installation
				var store attestationStore
				if adapter == "file" {
					inst, store = onDirectoryTarget(t, h, marked)
				} else {
					inst, _, store = onFakeTarget(t, h, marked)
				}
				applyOnce(t, h)

				own := ownPrefix(t, inst)
				for _, name := range localNames(t, h) {
					data, ok := store.get(own + "/" + name)
					require.True(t, ok, "%s was not pushed", name)
					store.put(t, own+"2/"+name, data)
					store.del(t, own+"/"+name)
				}

				check := pushedCheck(t, h)
				assert.Equal(t, string(events.CheckWarn), check.Status)
				assert.Contains(t, check.Message, "1 of 1 attestation(s) are only on this machine")

				result, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
				require.NoError(t, err)
				assert.Contains(t, result.Summary, "pushed 1 attestation(s)")
				assert.ElementsMatch(t, localNames(t, h), underPrefix(store.keys(t), own))
			})
		}
	}
}

// TestStatementsAnOlderManagerPushedFlatCountAsPushed. The upgrade, on a
// target not marked prefix-only: what an older manager pushed flat is on the
// target, so nothing is pushed again and doctor reports nothing missing; the
// first operation pushes its own statement alone, under the prefix.
func TestStatementsAnOlderManagerPushedFlatCountAsPushed(t *testing.T) {
	h := verifyHarness(t)
	inst, store := onDirectoryTarget(t, h, false)
	attestedWithoutTarget(t, h, inst, 2)
	flat := pushFlat(t, h, store)
	require.Len(t, flat, 4)

	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	assert.Contains(t, check.Message, "2 attestation(s), all pushed")
	dry, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.Contains(t, dry.Summary, "every one of 2 attestation(s) is already on 1 target")

	before := localNames(t, h)
	applyOnce(t, h)
	var filed []string
	for _, name := range localNames(t, h) {
		if !slices.Contains(before, name) {
			filed = append(filed, name)
		}
	}
	require.Len(t, filed, 2, "the operation filed one signed statement")

	keys := store.keys(t)
	assert.ElementsMatch(t, filed, underPrefix(keys, ownPrefix(t, inst)),
		"the operation pushed more than its own statement")
	assert.ElementsMatch(t, flat, flatKeys(keys), "the flat statements were touched")
	assert.Equal(t, string(events.CheckOK), pushedCheck(t, h).Status)
}

// TestATargetAlreadyPrefixOnlyNeedsOneAttestPush. Decision 23: the flat prefix
// is not listed there, so the statements this machine holds are missing under
// its prefix until one `attest push` copies them, and the flat copies stay.
func TestATargetAlreadyPrefixOnlyNeedsOneAttestPush(t *testing.T) {
	h := verifyHarness(t)
	inst, fake, store := onFakeTarget(t, h, true)
	own := ownPrefix(t, inst)
	fake.ListablePrefixes = []string{"offsite/" + own}
	attestedWithoutTarget(t, h, inst, 2)
	flat := pushFlat(t, h, store)
	bytesBefore := map[string][]byte{}
	for _, key := range flat {
		bytesBefore[key], _ = store.get(key)
	}

	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Message, "2 of 2 attestation(s) are only on this machine")
	assert.Contains(t, check.Remedy, "attest push")

	first, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, first.Summary, "pushed 2 attestation(s)")
	second, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, second.Summary, "every one of 2 attestation(s) is already on 1 target")
	assert.Equal(t, string(events.CheckOK), pushedCheck(t, h).Status)

	keys := store.keys(t)
	assert.ElementsMatch(t, localNames(t, h), underPrefix(keys, own))
	assert.ElementsMatch(t, flat, flatKeys(keys))
	for key, data := range bytesBefore {
		after, _ := store.get(key)
		assert.Equal(t, data, after, "%s was rewritten", key)
	}
}

// TestAPrefixOnlyTargetIsListedOnlyUnderTheInstallationsPrefix. A store that
// refuses a listing of attestations/ is enough for every reader, and flat keys
// there, ours by name or not, are neither read nor touched.
func TestAPrefixOnlyTargetIsListedOnlyUnderTheInstallationsPrefix(t *testing.T) {
	ctx := context.Background()
	h := verifyHarness(t)
	inst, fake, store := onFakeTarget(t, h, true)
	own := ownPrefix(t, inst)
	fake.ListablePrefixes = []string{"offsite/" + own}
	store.put(t, "attestations/op_01NEIGHBOUR.json", []byte("{}"))

	keepAttestations(t, h, inst, 1)
	applyOnce(t, h)
	applyOnce(t, h)
	assert.Len(t, statementsOnDisk(t, h), 1, "the prune could not list the target, so it kept everything")
	assert.Equal(t, string(events.CheckOK), pushedCheck(t, h).Status)
	result, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	report, ok := result.Data.(ops.AttestPushReport)
	require.True(t, ok)
	assert.False(t, report.Unreachable(), "%+v", report.Targets)

	data, ok := store.get("attestations/op_01NEIGHBOUR.json")
	require.True(t, ok)
	assert.Equal(t, []byte("{}"), data)
	assert.Equal(t, []string{"attestations/op_01NEIGHBOUR.json"}, flatKeys(store.keys(t)))
}

// TestAPairIsWholeInOneLayout. A statement counts as on a target once,
// whichever layout holds it, and only where one layout holds both its document
// and its signature: a reader of either could not check it otherwise.
func TestAPairIsWholeInOneLayout(t *testing.T) {
	h := verifyHarness(t)
	inst, _, store := onFakeTarget(t, h, false)
	attestedWithoutTarget(t, h, inst, 1)
	own := ownPrefix(t, inst)
	names := localNames(t, h)
	require.Len(t, names, 2)
	doc, sig := names[0], names[1]
	read := func(name string) []byte {
		data, err := os.ReadFile(filepath.Join(h.Paths.AttestationsDir(), name))
		require.NoError(t, err)
		return data
	}

	// Whole flat, half under the prefix: on the target, once.
	store.put(t, "attestations/"+doc, read(doc))
	store.put(t, "attestations/"+sig, read(sig))
	store.put(t, own+"/"+doc, read(doc))
	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	assert.Contains(t, check.Message, "1 attestation(s), all pushed")

	// The document in one layout and its signature in the other: missing.
	store.del(t, "attestations/"+doc)
	store.del(t, own+"/"+doc)
	store.put(t, "attestations/"+doc, read(doc))
	store.del(t, "attestations/"+sig)
	store.put(t, own+"/"+sig, read(sig))
	check = pushedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status, "a pair split across layouts counted as pushed")

	_, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.ElementsMatch(t, names, underPrefix(store.keys(t), own))
}

// TestAListingIsReadWhole. No listing is capped (decision 13): the push state
// infers absence from what came back, so a cap would report every statement
// past it as missing. Keys of other installations that sort before ours, in
// both layouts, must not push ours out.
func TestAListingIsReadWhole(t *testing.T) {
	h := verifyHarness(t)
	_, _, store := onFakeTarget(t, h, false)
	applyOnce(t, h)
	applyOnce(t, h)
	for i := range 1500 {
		store.put(t, fmt.Sprintf("attestations/op_00%05d.json", i), []byte("{}"))
		store.put(t, fmt.Sprintf("attestations/demo/inst_00%05d/op_00.json", i), []byte("{}"))
	}
	require.Greater(t, len(store.keys(t)), 3000)

	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	dry, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)
	assert.Contains(t, dry.Summary, "every one of 2 attestation(s)")
}

// TestAnOldPolicyOnAPrefixOnlyTargetIsToldTheLineToAdd. A credential that
// lists `attestations` and not the installation's prefix cannot read a
// prefix-only target after the upgrade (§9). Its pushes still go, the prune
// keeps everything, and doctor and `attest push` name the prefix to add.
func TestAnOldPolicyOnAPrefixOnlyTargetIsToldTheLineToAdd(t *testing.T) {
	h := verifyHarness(t)
	inst, fake, store := onFakeTarget(t, h, true)
	own := ownPrefix(t, inst)
	fake.ListablePrefixes = []string{"offsite/attestations"}
	applyOnce(t, h)
	assert.NotEmpty(t, underPrefix(store.keys(t), own), "a credential that cannot list stopped the push")

	check := pushedCheck(t, h)
	assert.Equal(t, string(events.CheckWarn), check.Status)
	assert.Contains(t, check.Remedy, own, "doctor did not name the prefix to list")

	result, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	report, ok := result.Data.(ops.AttestPushReport)
	require.True(t, ok)
	require.True(t, report.Unreachable())
	assert.Contains(t, report.Hint(), own)

	// Not on a target not marked: there the listing a credential limited
	// to the prefix refuses is attestations/, and the line is not missing.
	fake.ListablePrefixes = []string{"offsite/" + own}
	inst.Backup.Targets[0].PrefixOnly = false
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	result, err = ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	report, ok = result.Data.(ops.AttestPushReport)
	require.True(t, ok)
	require.True(t, report.Unreachable())
	assert.Empty(t, report.Hint())
	assert.NotContains(t, pushedCheck(t, h).Remedy, own)
}

// TestTheLineToAddIsWhereTheStoreSeesIt. A policy's `s3:prefix` starts below
// the bucket, so on s3://bucket/prod the line is prod/attestations/<product>/<id>
// (objects-on-a-target.md: "put `prod/` before every key and pattern"). Named
// relative to the target, it would be a line that lists nothing.
func TestTheLineToAddIsWhereTheStoreSeesIt(t *testing.T) {
	h := verifyHarness(t)
	fake := fakes.NewBackupTarget()
	fake.Scheme = "s3"
	h.Deps.Targets, h.Deps.Objects = fake, fake
	inst := signingInstallation(t, h)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "s3://bucket/prod", PrefixOnly: true}}
	attestedWithoutTarget(t, h, inst, 1)
	own := ownPrefix(t, inst)
	fake.ListablePrefixes = []string{"bucket/prod/attestations"}

	result, err := ops.AttestPush(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	report, ok := result.Data.(ops.AttestPushReport)
	require.True(t, ok)
	require.True(t, report.Unreachable())
	assert.Contains(t, report.Hint(), "list prod/"+own+" ")
	assert.Contains(t, pushedCheck(t, h).Remedy, "list prod/"+own+" ")
}
