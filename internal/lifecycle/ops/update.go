package ops

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// UpdateOptions configures an update.
type UpdateOptions struct {
	Options

	// Ref is the bundle reference: a path today, a URL or an OCI reference
	// once the sources in RFC 0004 land.
	Ref string

	// ExpectDigest pins the bundle. When set, a mismatch refuses the
	// update; when empty the digest is recorded but not compared, because
	// there is nothing to compare it against.
	ExpectDigest string

	// To selects a release already in the store by version, instead of
	// pointing at a bundle. Sugar for passing its path: the store is
	// populated by `release fetch`, and an operator should not have to know
	// the layout to install from it.
	To string

	// Channel is the channel an unattended update's release was staged
	// from, which its index is judged against under the lock (RFC 0037
	// decision 3). Empty for an operator's update, which reads no index.
	Channel string

	// AllowOlder installs a release older than the one running, which is
	// otherwise refused (RFC 0037 decision 4). Per run and journalled: going
	// back past what a machine has seen is a decision made each time.
	AllowOlder bool

	// Parameters are values for the release being installed, `--set` and
	// `--set-file` (#346): checked against what it declares, and recorded
	// once the update has converged on them, so one that rolls back
	// records none. The journal names them and never quotes one.
	Parameters map[string]string

	// pending names the values in Parameters a document left pending for
	// the release (RFC 0058 decision 5), rather than ones given with --set:
	// a resume reads them from pending again, and asks for none of them.
	pending []string

	// pendingDone is a resume whose run recorded what it took from pending
	// already: what is pending now is for a later update, so it takes none
	// of it and clears none of it.
	pendingDone bool

	// named is the desired-state document that named this release (RFC
	// 0068), which its journal and its statement name (decision 19).
	// Set, the staged candidate must still be that release under the
	// lock (decision 5).
	named *domain.AttestedDesiredState

	// namedMode is the sync.allow_release the named release's gate was
	// decided under, which must still hold under the lock.
	namedMode string
}

// Update installs a new release over the current one.
//
// The convergence half is `apply`'s pipeline, reused verbatim: what `update`
// adds in front of it is verification, a compatibility gate, a backup, and the
// staging step whose compensation returns the release pointer to where it
// started. A failed update leaves the previously running release current.
func Update(ctx context.Context, d *Deps, opts UpdateOptions) (Result, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	WarnPasswordInRef(d, opts.Ref)
	if err := refuseWhileStopped(inst, "`morzer update`"); err != nil {
		return Result{}, err
	}

	// The release that is current when the operation begins. Zero on a
	// machine that has never had one, in which case `update` is a first
	// install and upgrade_from does not apply.
	from, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return Result{}, err
	}

	// Before the new bundle is resolved, and from the release running now.
	// An installation created before schema 10 has no recorded options, and
	// an update is exactly the operation that can change them -- so the
	// baseline has to be taken from what is installed, while it still is.
	//
	// **The resolution error is returned, not skipped.** Skipping it left
	// the baseline nil, which reads as "created before schema 10" and waves
	// any change through -- so an installation whose release tree had been
	// pruned or damaged was the one case where a renamed project could still
	// take a deployment's volumes away from it. Reproduced, then fixed:
	// TestAnUpdateWithNoResolvableBaselineIsRefused.
	//
	// The same release is what a failure would fall back to, and what it can
	// read decides whether falling back is still possible once migrations
	// have run (stepMigrate). Unreadable here is not a refusal when the
	// baseline is already recorded: it is recorded as unknown, which the
	// migrate step treats as unable to read anything.
	baseline := inst.RuntimeOptions
	var (
		fallback *fallbackRelease
		running  domain.Release
	)
	if !from.IsZero() {
		var relErr error
		running, relErr = d.resolveCurrentRelease(ctx, from)
		if relErr != nil && baseline == nil {
			return Result{}, relErr
		}
		if baseline == nil {
			baseline = runtimeBaseline(inst, running)
		}
		fallback = &fallbackRelease{
			Version:       from.Version,
			Compatibility: running.Manifest.EffectiveCompatibility(inst.RuntimeName()),
			Known:         relErr == nil,
		}
		if relErr == nil {
			fallback.Secrets = declaredSecrets(running)
		}
	}
	inst.RuntimeOptions = baseline

	source, staged, cleanup, err := d.resolveUpdateTarget(ctx, opts)
	// Whatever had to be brought down to read the bundle is scratch, and
	// goes when the operation does. The release itself has already been
	// copied into the store by then.
	defer cleanup()
	if err != nil {
		return Result{}, err
	}

	// The release about to be introduced, against what this installation was
	// created with. Before the operation rather than inside it: a
	// precondition found mid-step is reported as a compensated failure, and
	// the sentence that says the project changed would arrive under an exit
	// code meaning "nothing happened".
	if err := d.refuseRuntimeOptionChange(inst, staged); err != nil {
		return Result{}, err
	}
	if err := staged.PlatformRefusal(d.platform()); err != nil {
		return Result{}, err
	}
	// And the runtime the installation is fixed to, which a release may
	// narrow away from this platform while still being made for it (RFC
	// 0084 decision 6). `sync` installs through here.
	if err := staged.Manifest.RuntimeRefusal(inst.RuntimeName(), d.platform()); err != nil {
		return Result{}, err
	}
	if err := refuseUndeclaredProfile(inst, staged, opts.Profiles, d.platform()); err != nil {
		return Result{}, err
	}
	d.warnOneRunProfile(inst, opts.Profiles)

	opID := d.newOpID()
	var prior *domain.OperationRecord
	if opts.Resume {
		if prior, err = d.findResumable(ctx, domain.OpTypeUpdate); err != nil {
			return Result{}, err
		}
		// The choice the interrupted run journaled holds for its resume.
		// generate-secrets re-runs, as every idempotent step does, and with
		// this command's options it would generate what the operator said
		// to leave alone.
		if prior != nil && prior.Flags["generate_secrets"] == "false" {
			opts.NoGenerateSecrets = true
		}
		// Only for the release the interrupted run was installing: the
		// operator crossed the floor for that one, not for whatever the
		// resuming command names.
		if prior != nil && prior.Flags["allow_older"] == "true" && prior.To.Equal(staged.Version()) {
			opts.AllowOlder = true
		}
	}
	if err := refuseOlderThanInstalled(from, staged, opts.AllowOlder); err != nil {
		return Result{}, err
	}
	// Before the operation, as the checks above are: a value the release
	// needs and nobody gave is refused with nothing stopped and nothing to
	// undo, where it used to fail the render or the health check after the
	// downtime (#346). The merged values are the new release's; the ones
	// read here are what the lock re-check compares.
	recorded := inst
	if err := refuseSetOfManaged(inst, staged, opts.Parameters, opts.Force); err != nil {
		return Result{}, err
	}
	// From the installation as recorded, before the values are merged in.
	opts.pendingDone = prior != nil && (stepSucceeded(*prior, "record-parameters") || recordLanded(inst, *prior))
	if inst, opts.Parameters, opts.pending, err = withUpdateParameters(inst, staged, opts, prior); err != nil {
		return Result{}, err
	}
	if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
		return Result{}, err
	}

	// Its render keeps what it replaces on disk, where a resumed run's undo
	// finds it (#813).
	opts.undo = cmp.Or(excludeID(prior), opID)
	op := engine.Operation{
		ID:          opID,
		Type:        domain.OpTypeUpdate,
		Description: describe(domain.OpTypeUpdate, from.Version, staged.Version()),
		From:        from.Version,
		To:          staged.Version(),
		Steps:       updateSteps(d, inst, from, fallback, source, staged, opts, prior),
		Flags:       carryReplaced(updateFlags(inst, opts), prior),
		// Before its point of no return, an interrupted update puts back
		// what it changed, as a failed one does: left interrupted, the
		// release still serving would run over the new one's rendered
		// files until somebody resumed it (#813). Past the point it is
		// resumed. So is a resume, as the crash before it left it: its
		// steps before the restore point have nothing that puts back
		// what the first run rendered.
		CompensateInterrupted: prior == nil,
	}
	switch {
	case opts.named != nil:
		op.Flags["document_serial"] = strconv.FormatInt(opts.named.Serial, 10)
		op.Flags["document_digest"] = opts.named.Digest
		op.Flags["document_authority_key_id"] = opts.named.AuthorityKeyID
	case inst.Sync.ReleaseInForce(d.now()):
		// An operator's update while the authority owns the release:
		// a hold binds the timer, not a person, and the journal says
		// what the document said (RFC 0068 decision 10).
		op.Flags["authority_release"] = inst.Sync.Release.Version
		if inst.Sync.Release.Hold {
			op.Flags["authority_release"] = "hold"
		}
	}
	// What its record step drops of what was left pending, named before it
	// runs, as the journal names every value it is given (RFC 0058 decision 7).
	if dropped := undeclaredPending(inst, staged); len(dropped) > 0 && clearsPending(inst, opts) {
		op.Flags["pending_dropped"] = strings.Join(dropped, ",")
	}
	// A resume continues its run, so its record keeps every name and digest
	// that run was given, beside those given again: a resume given some, or
	// none because its run recorded them, still names the rest, and a
	// later resume is held to them. A value given again matched its digest.
	if prior != nil {
		for _, key := range []string{"set", "pending", "pending_dropped", "set_digest"} {
			entries := slices.Concat(strings.Split(prior.Flags[key], ","), strings.Split(op.Flags[key], ","))
			entries = slices.DeleteFunc(entries, func(e string) bool { return e == "" })
			slices.Sort(entries)
			if entries = slices.Compact(entries); len(entries) > 0 {
				op.Flags[key] = strings.Join(entries, ",")
			}
		}
		// The document a named install's run was for, which its resume
		// still is, in the journal and the statement (RFC 0068).
		for _, key := range []string{"document_serial", "document_digest", "document_authority_key_id"} {
			if v := prior.Flags[key]; v != "" && op.Flags[key] == "" {
				op.Flags[key] = v
			}
		}
	}

	var result engine.Result
	runErr := d.withResumeLock(ctx, opID, prior, domain.OpTypeUpdate, opts.Options, func(ctx context.Context) error {
		if err := d.refuseIfStoppedNow(ctx, "`morzer update`"); err != nil {
			return err
		}
		// The running release's: the failed unit on disk is its step, and
		// one the new release adds has not run (RFC 0075 decision 23).
		if err := d.refuseHeldByBootStep(ctx, inst, running, false); err != nil {
			return err
		}
		// Under the lock, because it is a read-modify-write of a record
		// `config set` and `init --repair` also write.
		if !opts.DryRun {
			if err := d.persistRuntimeBaseline(ctx, baseline); err != nil {
				return err
			}
		}
		// Re-checked under the lock; see the same rechecks in Apply.
		var err error
		if opts.Resume {
			if prior, err = d.refreshResumable(ctx, domain.OpTypeUpdate, prior); err != nil {
				return err
			}
		}
		if err := d.gateUnfinished(ctx, excludeID(prior)); err != nil {
			return err
		}
		if err := d.refuseMovedRelease(ctx, from); err != nil {
			return err
		}
		if err := d.refuseChangedInstallation(ctx, recorded, staged.Manifest.Parameters); err != nil {
			return err
		}
		if err := d.refuseChangedPending(ctx, recorded); err != nil {
			return err
		}
		switch {
		case opts.named != nil:
			if err := d.refuseNamedMoved(ctx, staged, opts.Channel, *opts.named, opts.namedMode); err != nil {
				return err
			}
		case opts.Unattended:
			// The timer's install, while a document applied as it
			// staged took the release (RFC 0068 decision 15).
			if err := d.refuseAuthorityOwned(ctx, staged); err != nil {
				return err
			}
		}
		if opts.Unattended {
			// An index record that cannot be read is this machine's own
			// failure, refused as such, and never a held index.
			if opts.named != nil && consultsIndex(inst.Policy) {
				if _, err := d.channelIndexRecords(); err != nil {
					return err
				}
			}
			if err := d.refuseHeldForIndex(ctx, staged, opts.Channel); err != nil {
				// Only the index's own refusal is index-expired; a
				// state that cannot be read is a preflight refusal.
				if opts.named != nil && errors.Is(err, domain.ErrValidation) {
					return &releaseRefusal{class: domain.ReleaseIndexExpired, err: err}
				}
				return err
			}
		}
		result, err = d.Engine.Run(ctx, op, d.engineOptions(opts.Options, inst.ID, prior))
		d.dropUndo(opts.Options, result.Record)
		if err == nil && result.Record.Status == domain.StatusSucceeded && !opts.DryRun {
			d.reconcileUnitsAfterConverge(ctx)
			if opts.AllowOlder {
				d.lowerFollowedMarkOrWarn(ctx, staged.Version())
			}
		}
		return err
	})

	data := map[string]any{
		"from":   from.Version.String(),
		"to":     staged.Version().String(),
		"digest": staged.Digest,
		"root":   staged.Root,
	}
	bootSteps := d.bootStepChanges(running, staged, inst)
	if opts.DryRun {
		preview := previewUpdate(fallback, inst, running, source)
		preview.BootSteps = bootSteps
		data["preview"] = preview
	}
	out := Result{
		Record:  result.Record,
		Summary: updateSummary(result.Record, from, staged, opts.DryRun),
		Data:    data,
	}
	if out.Summary != "" && !opts.DryRun {
		out.Summary += d.bootStepsNote(ctx, bootSteps)
	}
	d.notifyFinished(ctx, opID, domain.OpTypeUpdate, result.Record, runErr)
	out.Facts = d.refreshFactsAfter(ctx, opts.Options, result.Record, runErr)

	// An update is the operation the chain check is really about: it is one
	// of the two that move a version, so a machine whose updates filed no
	// statement has a chain nothing can follow. Emitted on failure too --
	// the update that rolled back is what an incident review reads.
	if !opts.DryRun {
		in := attestationInputs(attestedInstallation(inst, staged, result.Record),
			staged, from, from.Version, renderedConfigFor(result.State))
		in.Verification.SignatureVerified, in.Verification.KeyID = verifiedHere(result.State)
		in.DesiredState = opts.named
		if in.DesiredState == nil {
			in.DesiredState = documentFromFlags(op.Flags)
		}
		emitAttestation(ctx, d, result.Record, in)
	}

	if runErr != nil {
		return out, runErr
	}
	return out, nil
}

// materialiseSource returns a directory the bundle's manifest can be read from.
//
// A reference that already names an unpacked bundle is used in place. Anything
// else -- an archive today, a URL or an OCI artifact later -- has to be brought
// down before its manifest, its compatibility declarations or its hooks can be
// looked at, and the staging directory is where that happens. It is scratch by
// definition, which is what makes doing it during a dry run acceptable: a plan
// that refused to fetch could not tell the operator anything about the release
// they asked about.
//
// The caller removes what this creates; see the cleanup returned by
// resolveUpdateTarget.
func (d *Deps) materialiseSource(ctx context.Context, ref ports.Ref) (root string, cleanup func(), err error) {
	if isUnpackedBundle(ref.Location) {
		return ref.Location, func() {}, nil
	}

	if err := atomicfs.MkdirAll(d.Paths.StagingDir(), 0o750); err != nil {
		return "", func() {}, err
	}
	// The cleanup below never runs for an update killed mid-fetch, and
	// what it leaves is the bundle's size (#725).
	for _, dir := range d.staleFetchStaging() {
		_ = atomicfs.RemoveAll(dir)
	}
	staging, err := os.MkdirTemp(d.Paths.StagingDir(), "fetch-")
	if err != nil {
		return "", func() {}, domain.Internal(err, "cannot create a staging directory")
	}
	cleanup = func() { _ = atomicfs.RemoveAll(staging) }

	if _, err := d.Source.Fetch(ctx, ref, staging); err != nil {
		cleanup()
		return "", func() {}, err
	}
	return staging, cleanup, nil
}

// unreadableLiveRelease is the refusal to move the installed release aside
// because it cannot be read: on a transient read failure, `current` would be
// left dangling.
func unreadableLiveRelease(root string) error {
	return domain.InstallationError(nil,
		"the currently installed release at %s cannot be read", root).
		WithHint("run `morzer doctor`; if the directory is damaged, " +
			"restore from a backup rather than updating over it")
}

// moveAsDebris moves a tree at a release's path that will not load aside, as
// .staging-debris-<n> beside it, kept for inspection until the next one
// replaces it. Renamed aside first, older debris removed after: the reverse
// order would destroy the one kept tree and then fail the rename on the same
// transient class this exists to survive, retaining nothing. A failed removal
// leaves an extra tree, not a lost one, so it does not fail.
func moveAsDebris(root string) (string, error) {
	parent := filepath.Dir(root)
	aside := filepath.Join(parent, fmt.Sprintf(".staging-debris-%d", time.Now().UnixNano()))
	if err := os.Rename(root, aside); err != nil {
		return "", domain.Internal(err, "cannot move the unreadable tree at %s aside", root)
	}
	older, _ := filepath.Glob(filepath.Join(parent, ".staging-debris-*"))
	for _, dir := range older {
		if dir != aside {
			_ = atomicfs.RemoveAll(dir)
		}
	}
	return aside, nil
}

// fetchStagingMaxAge is how old a fetch's scratch directory is before another
// fetch removes it (#725). A fetch runs before the deployment lock is taken,
// and a dry run's without it, so a younger one may be another command's fetch
// still in progress: the age is what tells a killed one apart.
const fetchStagingMaxAge = 24 * time.Hour

// storeFetchPrefix names the directory a fetch into the release store writes
// in, beside the store (FetchIntoStore).
const storeFetchPrefix = ".fetch-"

// staleFetchStaging lists the fetch directories nothing under which changed for
// fetchStagingMaxAge, which only an update or a fetch into the store killed
// before its cleanup ran leaves behind.
func (d *Deps) staleFetchStaging() []string {
	cutoff := d.now().Add(-fetchStagingMaxAge)
	dirs, _ := filepath.Glob(filepath.Join(d.Paths.StagingDir(), "fetch-*"))
	store, _ := filepath.Glob(filepath.Join(d.Paths.OptDir, storeFetchPrefix+"*"))
	dirs = append(dirs, store...)
	var stale []string
	for _, dir := range dirs {
		if info, err := os.Lstat(dir); err == nil && info.IsDir() && !touchedSince(dir, cutoff) {
			stale = append(stale, dir)
		}
	}
	return stale
}

// touchedSince reports whether anything under dir, dir included, changed after
// cutoff. A download still writing its file is a live fetch however long ago
// it began, and a file growing leaves its directory's time where it was. What
// cannot be read counts as changed: kept, never removed on a guess.
func touchedSince(dir string, cutoff time.Time) bool {
	touched := false
	_ = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, err error) error {
		var info fs.FileInfo
		if err == nil {
			info, err = entry.Info()
		}
		if err != nil || info.ModTime().After(cutoff) {
			touched = true
			return fs.SkipAll
		}
		return nil
	})
	return touched
}

// isUnpackedBundle reports whether a location can be read as a release where it
// stands, without fetching anything.
func isUnpackedBundle(location string) bool {
	if location == "" {
		return false
	}
	info, err := os.Stat(location)
	if err != nil || !info.IsDir() {
		return false
	}
	_, err = os.Stat(filepath.Join(location, release.ManifestFileName))
	return err == nil
}

// resolveUpdateTarget reads the bundle without mutating anything, and returns
// it twice: rooted where it currently lives, and rooted where it will live.
//
// Both are needed before the engine runs, because the step list is built up
// front and the apply steps close over the release they converge to. The
// content digest is computed from file contents, paths and the executable bit,
// so it is identical either side of the copy -- which is what lets the staging
// step assert the copy was faithful rather than assume it.
func (d *Deps) resolveUpdateTarget(
	ctx context.Context,
	opts UpdateOptions,
) (source, staged domain.Release, cleanup func(), err error) {
	cleanup = func() {}

	switch {
	case opts.Ref == "" && opts.To == "":
		return domain.Release{}, domain.Release{}, cleanup,
			domain.Usage("no release was given").
				WithHint("pass a bundle path, e.g. `morzer update ./bundle`, " +
					"or --to <version> for one already in the release store")
	case opts.Ref != "" && opts.To != "":
		return domain.Release{}, domain.Release{}, cleanup,
			domain.Usage("--to and a bundle path are alternatives").
				WithHint("--to installs a release already in the store; " +
					"a path installs one from outside it")
	case opts.To != "":
		// Already in the store: nothing to fetch, so the source and the
		// destination are the same directory and staging is a no-op.
		installed, err := d.resolveInstalled(opts.To)
		if err != nil {
			return domain.Release{}, domain.Release{}, cleanup, err
		}
		opts.Ref = installed.Root
	}

	if d.Source == nil {
		return domain.Release{}, domain.Release{}, cleanup,
			domain.Internal(nil, "no release source is configured")
	}

	ref, err := ports.ParseRef(opts.Ref)
	if err != nil {
		return domain.Release{}, domain.Release{}, cleanup, err
	}
	ref.Digest = opts.ExpectDigest

	// Resolve does not mutate the installation, so a reference this build
	// cannot fetch -- or one whose digest does not match -- fails before the
	// lock is even taken.
	resolved, err := d.Source.Resolve(ctx, ref)
	if err != nil {
		return domain.Release{}, domain.Release{}, cleanup, err
	}

	sourceRoot, cleanup, err := d.materialiseSource(ctx, ref)
	if err != nil {
		return domain.Release{}, domain.Release{}, cleanup, err
	}

	source, err = release.Load(sourceRoot)
	if err != nil {
		return domain.Release{}, domain.Release{}, cleanup, err
	}
	d.warnDeprecations(source.Manifest)
	if resolved.Version.IsZero() || !resolved.Version.Equal(source.Version()) {
		return domain.Release{}, domain.Release{}, cleanup,
			domain.Internal(nil, "source resolved %s but the bundle declares %s",
				resolved.Version, source.Version())
	}

	staged = source
	staged.Root = d.Paths.ReleaseDir(source.Version().String())

	// A version already present in the store with different content is a
	// conflict, not something to overwrite: two different bundles claiming
	// one version is exactly what content-addressed identity exists to
	// catch. Detected here rather than mid-operation so it reports as a
	// validation failure with nothing journaled as rolled back.
	if existing, loadErr := release.Load(staged.Root); loadErr == nil {
		if !atomicfs.SameDigest(existing.Digest, source.Digest) {
			return domain.Release{}, domain.Release{}, cleanup,
				domain.ValidationError(domain.ErrDigestMismatch,
					"release %s is already installed with a different digest", source.Version()).
					WithHint("installed %s, incoming %s — these are different bundles "+
						"claiming the same version. A vendor iterating on a release "+
						"should publish a prerelease (1.4.1-dev.7.gabc1234) rather than "+
						"republishing one", shortDigest(existing.Digest), shortDigest(source.Digest))
		}
	}

	return source, staged, cleanup, nil
}

func updateFlags(inst domain.Installation, opts UpdateOptions) map[string]string {
	// Redacted as the stored source reference is: the flags go into the
	// journal and into every notification, and a bundle URL may carry a
	// password.
	flags := map[string]string{"ref": ports.RedactRefCredentials(opts.Ref)}
	if inst.Policy.SkipBackupBeforeUpdate {
		// A durable choice rather than a per-run one, and just as
		// consequential: the journal is where an incident review looks
		// for why there is no backup from just before this update.
		flags["skip_backup_policy"] = "true"
	}
	if opts.SkipBackup {
		// Recorded because it is the choice an incident review will want
		// to see was made deliberately.
		flags["skip_backup"] = "true"
	}
	if opts.ExpectDigest != "" {
		flags["expect_digest"] = opts.ExpectDigest
	}
	if opts.NoGenerateSecrets {
		// The reason a new release's secret is still unset after an
		// update that could have generated it (RFC 0036 decision 5).
		flags["generate_secrets"] = "false"
	}
	if opts.AllowOlder {
		flags["allow_older"] = "true"
	}
	if len(opts.Parameters) > 0 {
		// The names and a digest of each value, never a value: `history`
		// prints the flags, and a resumed run is given the values again
		// and held to these. Those a document left pending are named
		// apart, since a resume reads them from pending (RFC 0058).
		set := slices.DeleteFunc(slices.Sorted(maps.Keys(opts.Parameters)), func(name string) bool {
			return slices.Contains(opts.pending, name)
		})
		if len(set) > 0 {
			flags["set"] = strings.Join(set, ",")
		}
		if len(opts.pending) > 0 {
			flags["pending"] = strings.Join(opts.pending, ",")
		}
		digests := make([]string, 0, len(opts.Parameters))
		for _, name := range slices.Sorted(maps.Keys(opts.Parameters)) {
			digests = append(digests, parameterDigest(name, opts.Parameters[name]))
		}
		flags["set_digest"] = strings.Join(digests, ",")
	}
	return flags
}

// parameterDigest fingerprints a value given to an update as `name=<digest>`:
// SHA-256 over the name and the parsed value, cut to 16 hex digits, enough to
// tell a changed value from the same one. The name is in it so that one value
// given to two parameters does not read as the same.
func parameterDigest(name, value string) string {
	sum := sha256.Sum256([]byte(name + "\x00" + value))
	return name + "=" + hex.EncodeToString(sum[:8])
}

// withUpdateParameters merges the values given for the release being installed
// over the recorded ones, in memory, for the converge to render with, and
// returns them as their types normalise them, which is how they are recorded.
// Refused
// before anything runs: a name that release does not declare and a value it
// would not accept (ResolveParameters), and a parameter it gives no default
// that has no value.
//
// A resumed run is given the values its interrupted run was, checked against
// the digests that run journalled: again, when they were not recorded before it
// stopped, since the journal never had them, and the same ones whenever it is
// given any. A different value is a `config set` after the update.
//
// The values a document left pending for the release are taken as if given
// with --set (RFC 0058 decision 5), except a name --set gives too, and returned
// by name beside the merged values. A resume reads pending as it is then and is
// held to its run's digests the same way (decision 13); one whose run recorded
// its values already takes none, since what is pending now is for a later
// update.
func withUpdateParameters(inst domain.Installation, staged domain.Release, opts UpdateOptions,
	prior *domain.OperationRecord) (domain.Installation, map[string]string, []string, error) {
	declared := staged.Manifest.Parameters
	recordedAlready := prior != nil && stepSucceeded(*prior, "record-parameters")
	if prior != nil && !recordedAlready {
		var again []string
		for _, name := range strings.Split(prior.Flags["set"], ",") {
			if _, given := opts.Parameters[name]; name != "" && !given {
				again = append(again, name)
			}
		}
		if len(again) > 0 {
			return inst, nil, nil, domain.Usage("the interrupted update was given %s, and stopped before recording it",
				strings.Join(again, ", ")).
				WithHint("resume with the same values: --set %s=<value>", again[0])
		}
	}
	pending := map[string]string{}
	if !opts.pendingDone {
		pending = declaredValues(inst.PendingParameters(), declared)
		for name := range opts.Parameters {
			delete(pending, name)
		}
	}

	// Checked as the release will see them: what it declares of the recorded
	// values, then what was left pending for it, then what this update gives.
	next := declaredValues(inst.Parameters, declared)
	maps.Copy(next, pending)
	maps.Copy(next, opts.Parameters)
	resolved, err := domain.ResolveParameters(declared, next)
	if err != nil {
		return inst, nil, nil, err
	}
	if missing := domain.MissingValues(declared, next); len(missing) > 0 {
		refusal := domain.Usage("release %s declares no default for %s",
			staged.Version(), strings.Join(missing, ", "))
		if fromTheAuthority(inst, staged, missing[0]) {
			return inst, nil, nil, refusal.WithHint("give it in the authority's next document, "+
				"or with the update: --force --set %s=<value>", missing[0])
		}
		return inst, nil, nil, refusal.WithHint("give it with the update: --set %s=<value> (repeat --set for several)", missing[0])
	}

	given := make(map[string]string, len(opts.Parameters)+len(pending))
	for name := range opts.Parameters {
		given[name] = resolved[name]
	}
	for name := range pending {
		given[name] = resolved[name]
	}
	if prior != nil {
		journalled := strings.Split(prior.Flags["set_digest"], ",")
		var differ, changed []string
		for _, name := range slices.Sorted(maps.Keys(given)) {
			switch _, fromPending := pending[name]; {
			case slices.Contains(journalled, parameterDigest(name, given[name])):
			case fromPending:
				changed = append(changed, name)
			default:
				differ = append(differ, name)
			}
		}
		for _, name := range strings.Split(prior.Flags["pending"], ",") {
			if _, still := given[name]; name != "" && !still && !opts.pendingDone {
				changed = append(changed, name)
			}
		}
		if len(differ) > 0 {
			return inst, nil, nil, domain.Usage("the values of %s differ from what the interrupted update was given",
				strings.Join(differ, ", ")).
				WithHint("resume with the values it was given, and change them after it with `morzer config set`")
		}
		if len(changed) > 0 {
			slices.Sort(changed)
			return inst, nil, nil, domain.Usage("the values pending for %s changed since the interrupted update took them",
				strings.Join(changed, ", ")).
				WithHint("run `morzer update` without --resume to take the values pending now; "+
					"if it is refused over the interrupted run, write that off first with "+
					"`morzer status --clear-intervention=%s`", prior.ID)
		}
	}
	if len(given) == 0 {
		return inst, nil, nil, nil
	}
	merged := maps.Clone(inst.Parameters)
	if merged == nil {
		merged = map[string]string{}
	}
	maps.Copy(merged, given)
	inst.Parameters = merged
	return inst, given, slices.Sorted(maps.Keys(pending)), nil
}

// declaredValues is the recorded values a release declares. A value it stopped
// declaring is retire-parameters' to drop, not a check's to refuse.
func declaredValues(recorded map[string]string, declared map[string]domain.ParameterSpec) map[string]string {
	out := make(map[string]string, len(recorded))
	for name, value := range recorded {
		if _, ok := declared[name]; ok {
			out[name] = value
		}
	}
	return out
}

// journalledStep reports whether a journalled run had the step at all.
func journalledStep(rec domain.OperationRecord, id string) bool {
	return slices.ContainsFunc(rec.Steps, func(s domain.StepRecord) bool { return s.ID == id })
}

// stepSucceeded reports whether a journalled run finished the step, or found
// it done: a resume given no values skips record-parameters, its run's
// having recorded them.
func stepSucceeded(rec domain.OperationRecord, id string) bool {
	for _, step := range rec.Steps {
		if step.ID == id {
			return step.Status == domain.StepSucceeded || step.Status == domain.StepSkipped
		}
	}
	return false
}

// refuseOlderThanInstalled is the installed floor (RFC 0037 §5.1): a release
// older than the one running is refused, whatever it came from, a local path
// included, unless the operator says otherwise. A rollback is not an update and
// is never refused here.
func refuseOlderThanInstalled(from domain.ReleaseRecord, staged domain.Release, allow bool) error {
	if allow || from.IsZero() || !staged.Version().LessThan(from.Version) {
		return nil
	}
	return domain.IncompatibleError(nil, "%s is older than the installed %s",
		staged.Version(), from.Version).
		WithHint("`morzer rollback` returns to the previous release; to install an older " +
			"one on purpose, pass --allow-older, which is journalled")
}

// updateSummary says what happened, or what would. See applySummary: a plan
// runs no steps, and a summary that does not ask describes one as finished.
func updateSummary(rec domain.OperationRecord, from domain.ReleaseRecord,
	to domain.Release, dryRun bool) string {
	if rec.Status != domain.StatusSucceeded {
		return ""
	}
	if from.IsZero() {
		if dryRun {
			return fmt.Sprintf("would install %s %s", to.Name(), to.Version())
		}
		return fmt.Sprintf("installed %s %s", to.Name(), to.Version()) + replacedNote(rec.Flags)
	}
	if dryRun {
		return fmt.Sprintf("would update %s from %s to %s", to.Name(), from.Version, to.Version())
	}
	return fmt.Sprintf("updated %s from %s to %s", to.Name(), from.Version, to.Version()) + replacedNote(rec.Flags)
}

// updateSteps is the update pipeline: four steps of its own, then apply's.
func updateSteps(
	d *Deps,
	inst domain.Installation,
	from domain.ReleaseRecord,
	fallback *fallbackRelease,
	source, staged domain.Release,
	opts UpdateOptions,
	prior *domain.OperationRecord,
) []engine.Step {
	// The parameters the new release stopped declaring are dropped from the
	// installation before anything downstream resolves them, and the step
	// makes that durable. Both halves are needed: without the step the
	// value comes back on the next command, and without the drop here the
	// converge steps below still resolve against it and refuse the update.
	// A parameter the new release stopped declaring has to leave the
	// resolution before anything downstream resolves against it -- every
	// consumer validates the whole recorded map, so one retired name would
	// refuse the converge. That part is in memory and costs nothing to
	// redo.
	//
	// Making it durable is a separate step, and it runs *last*: see
	// stepRetireParameters.
	retired := domain.Parameters(inst.Parameters).ValidateAgainst(staged.Manifest.Parameters)
	if len(retired) > 0 {
		inst = withoutParameters(inst, retired)
	}

	steps := []engine.Step{
		stepVerifyBundle(d, inst, source, opts),
		stepCheckCompatibility(d, inst.RuntimeName(), from, fallback, staged),
		stepPreUpdateBackup(d, inst, from, staged, opts),
	}
	// Nothing was running before a first install, so there is nothing to
	// bring back.
	//
	// With the installation as recorded when the restore runs: never the
	// update's own values, which nothing saves before the converge has
	// passed, and not what the update read before its lock, which a
	// `config set` of a value only the running release declares may have
	// changed meanwhile.
	if !from.IsZero() {
		steps = append(steps, stepRestorePoint(d, d.State.LoadInstallation, from, false, opts.undo))
	}
	steps = append(steps, stepStageUpdate(d, from, source, staged, opts))

	// The convergence pipeline is apply's, reused against the new release.
	// Duplicating those eleven steps would mean two lists to keep in
	// agreement, and the second one would be the one nobody tests.
	//
	// A dry run plans against the bundle where it currently sits, because
	// nothing has been staged: reading from the release store would report
	// every template and hook as missing and tell the operator their bundle
	// was broken when it is merely not installed yet.
	converge := staged
	if opts.DryRun {
		converge = source
	}
	// Between staging and converging, because the images have to be on the
	// machine before the preflight that refuses without them -- and because
	// the bundle they come out of is only on disk once staging has put it
	// there. A dry run ingests from wherever the bundle currently sits, for
	// the same reason the converge does.
	steps = append(steps, stepIngestImages(d, fixedRelease(converge)))
	// Before the converge, so load-secrets reads, registers and renders
	// what it generates, and still refuses a new secret with no generator.
	steps = append(steps, stepGenerateSecrets(d, converge, fallback, opts.Options))
	// The ref the operator resolved is recorded with the release once it
	// becomes current, which is what gives `update --check` something to
	// query later without asking them to remember.
	convergeOpts := opts.Options
	convergeOpts.SourceRef = ports.RedactRefCredentials(opts.Ref)
	convergeOpts.PreviousVersion = from.Version
	steps = append(steps, applySteps(d, inst, converge, convergeOpts)...)
	// Also on a resume given none, when the run it continues had the step:
	// a resume plans the steps that run journalled, and the step finds
	// nothing left to record.
	// And to clear what a document left pending, recorded or not (RFC 0058
	// decision 7).
	clears := clearsPending(inst, opts)
	if len(opts.Parameters) > 0 || clears || (prior != nil && journalledStep(*prior, "record-parameters")) {
		steps = append(steps, stepRecordGivenParameters(d, opts.Parameters, staged, clears))
	}
	steps = append(steps, stepRetireParameters(d, staged))

	// Retention runs once a newer backup exists, and the pre-update backup
	// is one. Last, so a failed update removes nothing.
	prune := stepPruneBackups(d, inst, staged)
	prune.Check = tookNoBackup
	steps = append(steps, prune)
	if inst.Backup.HasTargets() {
		steps = append(steps, stepPruneRemoteBackups(d, inst, staged))
	}

	// A sandbox prunes after every update; a production machine does not,
	// and that asymmetry is deliberate rather than an oversight. On a
	// production host retention is an operator's decision about disk they
	// own, and removing a release behind their back is removing something
	// `rollback --to` might have wanted. A dev loop builds a release per
	// commit, each with its own images/ layout, and nothing else in the
	// system ever reclaims them. An operator who has made the decision says
	// so with `update.prune_releases` (#718), and gets the same step.
	if inst.IsDev() || inst.Update.PruneReleases {
		steps = append(steps, stepPruneReleases(d))
	}
	return steps
}

// withoutParameters copies an installation with the named parameters removed.
func withoutParameters(inst domain.Installation, names []string) domain.Installation {
	next := make(map[string]string, len(inst.Parameters))
	for k, v := range inst.Parameters {
		next[k] = v
	}
	for _, name := range names {
		delete(next, name)
	}
	inst.Parameters = next
	return inst
}

// attestedInstallation is the installation a statement describes once an
// update or a rollback to rel has finished. Its retire-parameters step is the
// last one that can fail, so the values rel does not declare are gone exactly
// when the operation succeeded, and the config digest beside the names was
// rendered without them.
func attestedInstallation(inst domain.Installation, rel domain.Release, rec domain.OperationRecord) domain.Installation {
	if rec.Status != domain.StatusSucceeded {
		return inst
	}
	return withoutParameters(inst, domain.Parameters(inst.Parameters).ValidateAgainst(rel.Manifest.Parameters))
}

// stepRecordGivenParameters records the values the update was given for the release
// it installs (#346). Last, with retire-parameters and for its reasons: the
// deployment has converged on them by now, so a stop before it leaves nothing
// to undo, and an abort leaves a working deployment whose state lacks the
// values, which a resume given them again records.
//
// Into the installation as recorded when it runs, as retire-parameters reads
// it, so a `config set` that landed meanwhile on another name stays.
//
// With clearsPending, the same write clears what a document left pending (RFC
// 0058 decision 7): the values the release declares are among those recorded,
// and the rest are dropped and named, as retire-parameters names what it
// retires. An update that fails or rolls back stops before this, and keeps
// them.
func stepRecordGivenParameters(d *Deps, values map[string]string, staged domain.Release, clearsPending bool) engine.Step {
	names := strings.Join(slices.Sorted(maps.Keys(values)), ", ")
	return engine.Step{
		ID:          "record-parameters",
		Description: "record the parameters given for the release",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		// Nothing to record on a resume whose run recorded them already.
		Check: func(context.Context, *engine.State) (bool, error) {
			return len(values) == 0 && !clearsPending, nil
		},
		// The names, never a value: a plan is printed, and saved by
		// whoever reviews it.
		PlanDetail: func(context.Context, *engine.State) (string, string) { return names, "" },
		Execute: func(ctx context.Context, st *engine.State) error {
			current, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			params := maps.Clone(current.Parameters)
			if params == nil {
				params = map[string]string{}
			}
			maps.Copy(params, values)
			current.Parameters = params
			var dropped []string
			if clearsPending {
				dropped = undeclaredPending(current, staged)
				current.Pending = nil
			}
			if err := d.saveInstallation(ctx, current); err != nil {
				return err
			}
			if names != "" {
				st.Detail("recorded %s", names)
			}
			if len(dropped) > 0 {
				// After the write, as retire-parameters tells it.
				d.Bus.Publish(events.Message(events.LevelWarn,
					"release %s does not declare %s; the pending value(s) are dropped",
					staged.Version(), strings.Join(dropped, ", ")))
				st.Detail("dropped pending %s", strings.Join(dropped, ", "))
			}
			return nil
		},
	}
}

// stepRetireParameters drops recorded values the new release no longer
// declares, and is the last step of the update on purpose. A rollback ends with
// it too, for the values only the release it leaves declared.
//
// A vendor may stop declaring a parameter; that is their decision and not a
// failure, which is why the operator is told rather than refused. But the
// recorded value cannot simply stay: every later resolve validates the whole
// map against the release's declarations, so one retired name would refuse
// `apply`, `config` and `status` from the first command after the update
// onwards -- with a message about a parameter the operator never typed.
//
// Last, because that is what makes it safe to interrupt. Nothing runs after it,
// so no failure can require it to be undone -- and a compensation could not
// undo it reliably anyway: a resumed run reloads an installation the values are
// already gone from, and would have nothing to put back. Everything before it
// unwinds with the values still recorded, which is correct, because what
// unwinds to is the release that declares them.
//
// Aborting rather than compensating for the same reason: by the time this runs
// the deployment is converged and healthy, and rolling that back over a failed
// bookkeeping write would be the tail wagging the dog. The operator is left
// with a working deployment and a state file one parameter stale, which the
// next command reports.
//
// What it retires is decided when it runs, from the installation as recorded
// then, not from what the operation read before it took the lock: a `config
// set` landing in between would otherwise stay recorded. Only a name the
// release does not declare can arrive that way, and nothing the converge
// rendered reads one, so the steps before it are no less right.
func stepRetireParameters(d *Deps, staged domain.Release) engine.Step {
	undeclared := func(inst domain.Installation) []string {
		return domain.Parameters(inst.Parameters).ValidateAgainst(staged.Manifest.Parameters)
	}

	return engine.Step{
		ID:          "retire-parameters",
		Description: "retire parameters the release does not declare",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			current, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return false, err
			}
			names := undeclared(current)
			st.Set(keyRetiring, names)
			return len(names) == 0, nil
		},
		// Named in the plan, because a dry run is where an operator gets
		// to see a state change before it happens, and "some parameters"
		// is not something anybody can review. From the read Check made,
		// so the names and whether the step runs come from one answer: a
		// plan takes no lock, and a second read could disagree with it.
		PlanDetail: func(_ context.Context, st *engine.State) (string, string) {
			names, _ := engine.GetTyped[[]string](st, keyRetiring)
			return strings.Join(names, ", "), ""
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			current, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			retired := undeclared(current)

			if err := d.saveInstallation(ctx, withoutParameters(current, retired)); err != nil {
				return err
			}

			// After the write, not before it: an operator told their
			// values were retired by an operation that then failed to
			// record it would have been told something untrue about
			// their own configuration.
			d.Bus.Publish(events.Message(events.LevelWarn,
				"release %s does not declare %s; the recorded value(s) are retired",
				staged.Version(), strings.Join(retired, ", ")))
			st.Detail("retired %s", strings.Join(retired, ", "))
			return nil
		},
	}
}

// keyRetiring is what retire-parameters' Check found to retire, for its plan.
const keyRetiring = "retiring-parameters"

// verifiedHere is the signature this operation's verify-bundle verified, as a
// statement reports its own check: true and the key, or nothing. The one
// operation that verifies a signature itself is `update`. Nil state is an update
// refused before the engine ran, which verified nothing.
func verifiedHere(st *engine.State) (*bool, string) {
	if st == nil {
		return nil, ""
	}
	check, err := engine.GetTyped[domain.SignatureCheck](st, keySignatureCheck)
	if err != nil {
		return nil, ""
	}
	verified := true
	return &verified, check.KeyID
}

// keySignatureCheck is the signature verify-bundle verified, if it verified one,
// which record-state writes into the release record.
const keySignatureCheck = "signature-check"

// verifyBundle runs the verifier and returns the id of the key a signature
// verified against, or "" when it verified none -- including when the verifier
// cannot say, which is then read as no signature verified rather than guessed.
func (d *Deps) verifyBundle(ctx context.Context, bundle ports.BundlePath, expect ports.Expectation) (string, error) {
	if r, ok := d.Verifier.(ports.SignatureReporter); ok {
		return r.VerifySigned(ctx, bundle, expect)
	}
	return "", d.Verifier.Verify(ctx, bundle, expect)
}

// stepVerifyBundle checks the bundle against what the operator expected before
// anything in it is trusted as configuration or executed as a hook.
func stepVerifyBundle(d *Deps, inst domain.Installation, source domain.Release, opts UpdateOptions) engine.Step {
	return engine.Step{
		ID:          "verify-bundle",
		Description: "verify bundle",
		Idempotent:  true,
		OnFailure:   engine.Abort, // nothing has mutated yet
		Timeout:     5 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			if d.Verifier == nil {
				return domain.Internal(nil, "no verifier is configured")
			}

			// The policy comes from the installation, never from the
			// bundle: a bundle asserting it needs no signature, or
			// naming the key that may sign it, would defeat the
			// check it is supposed to satisfy.
			key, err := d.verifyBundle(ctx, ports.BundlePath(source.Root), ports.Expectation{
				Digest:     opts.ExpectDigest,
				Required:   inst.Policy.RequireSignature,
				PublicKeys: inst.Policy.SigningKeys,
			})
			if err != nil {
				return d.refusedForShippedKey(ctx, source, inst.Policy, opts.ExpectDigest, err)
			}
			// The key a release ships is read, never trusted: an
			// installation without keys is told about it and
			// stays without them (RFC 0052 decisions 7 and 13).
			if len(inst.Policy.SigningKeys) == 0 {
				d.noteShippedKey(st, source)
			}
			if key != "" {
				st.Set(keySignatureCheck, domain.SignatureCheck{
					KeyID: key, OperationID: st.OpID, At: domain.NewTime(d.now()),
				})
			}

			if opts.ExpectDigest == "" {
				st.Detail("%s (digest not pinned)", shortDigest(source.Digest))
			} else {
				st.Detail("%s matches", shortDigest(source.Digest))
			}
			return nil
		},
	}
}

// stepCheckCompatibility is the gate. It mutates nothing and aborts on failure.
//
// `--force` deliberately does not bypass it: a release declaring it cannot be
// installed over what is running is stating a fact about its migrations, not
// expressing a preference.
func stepCheckCompatibility(
	d *Deps, runtime string, from domain.ReleaseRecord, fallback *fallbackRelease, staged domain.Release,
) engine.Step {
	// The bounds of the installation's runtime: none for one that keeps no
	// data (RFC 0084 decision 8).
	compat := staged.Manifest.EffectiveCompatibility(runtime)
	return engine.Step{
		ID:          "check-compatibility",
		Description: "check compatibility",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Timeout:     time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			// Here because this step runs early and again on every
			// resume, which is what keeps the state the migrate step
			// reads from depending on which process set it.
			if fallback != nil {
				st.Set(engine.KeyFallbackRelease, *fallback)
			}

			report := domain.CheckUpgrade(
				from.Version,
				staged.Version(),
				compat,
				d.ManagerVersion,
				from.SchemaAtInstall,
			)

			for _, w := range report.Warnings {
				st.Warn("%s", w)
			}
			if err := report.Err(); err != nil {
				return err
			}

			// The manager does not own the database. Saying so is
			// better than letting an operator believe the schema was
			// checked when no release reported one.
			if from.SchemaAtInstall == 0 && compat.DatabaseSchemaMax > 0 {
				st.Warn("database schema version is unknown, so the schema range was not checked")
			}
			return nil
		},
	}
}

// tookNoBackup skips the update's local retention when it took no backup of
// its own: retention makes room for a newer backup, and there is none.
func tookNoBackup(_ context.Context, st *engine.State) (bool, error) {
	ref, err := engine.GetTyped[ports.BackupRef](st, engine.KeyBackupRef)
	return err != nil || ref.IsZero(), nil
}

// stepPreUpdateBackup takes the backup an operator will want if this goes
// wrong.
//
// It has no Compensate on purpose: a backup taken immediately before a failed
// update is the most valuable artifact in the system at that moment, and its
// `pre-update` reason exempts the newest of them from retention pruning.
func stepPreUpdateBackup(
	d *Deps,
	inst domain.Installation,
	from domain.ReleaseRecord,
	staged domain.Release,
	opts UpdateOptions,
) engine.Step {
	return engine.Step{
		ID:          "pre-update-backup",
		Description: "pre-update backup",
		Idempotent:  false, // each run produces a separately identified backup
		OnFailure:   engine.Abort,
		Timeout:     2 * time.Hour,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			switch {
			case from.IsZero():
				// A first install has nothing to back up.
				return true, nil
			case opts.SkipBackup:
				st.Warn("skipping the pre-update backup at the operator's request")
				return true, nil
			case inst.Policy.SkipBackupBeforeUpdate:
				// The installation's own policy, which until now
				// was recorded, compared by doctor, and read by
				// nothing that decides anything.
				st.Warn("skipping the pre-update backup: " +
					"skip_backup_before_update is set for this installation")
				return true, nil
			case d.Backup == nil:
				return false, domain.BackupError(domain.ErrUnsupported,
					"no backup engine is configured").
					WithHint("re-run with --skip-backup --force to proceed without one")
			default:
				return false, nil
			}
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			// The update is about to reach a registry for its images, so
			// the helper this backup reads volumes through is fetched now
			// rather than refused for below. The pull step comes too late:
			// a machine installed before apply pulled the helper, or one
			// whose unused busybox `docker image prune -a` removed, has none.
			current, currentErr := d.currentReleaseFor(ctx)
			if len(staged.Manifest.PulledImageRefs()) > 0 && currentErr == nil {
				if cfg, err := d.runtimeConfig(current, inst, nil); err == nil {
					d.pullVolumeHelper(ctx, st, cfg)
				}
			}
			// The installed release's hook takes this backup, so its
			// parameters, as for any backup; none when it cannot be
			// read, as hookEnv gives none for a parameter that cannot
			// resolve. From the installation as recorded, as the restore
			// point reads it: `inst` has this update's values for the
			// release it installs, and has lost those it retires.
			hook := ports.HookContext{OperationID: st.OpID, OperationType: st.OpType, LogLevel: "info", Host: d.host()}
			if recorded, err := d.State.LoadInstallation(ctx); err == nil && currentErr == nil {
				hook = d.backupHook(st, current, recorded)
			}

			ref, err := d.Backup.Create(ctx, ports.Scope{
				Components: ports.AllComponents,
				Reason:     ports.ReasonPreUpdate,
				Hook:       hook,
			}, map[string]string{
				"from": from.Version.String(),
				"to":   staged.Version().String(),
			})
			if err != nil {
				return err
			}
			st.Set(engine.KeyBackupRef, ref)
			st.Detail("%s", ref.ID)

			d.pushPreUpdateBackup(ctx, st, inst, ref)
			return nil
		},
	}
}

// stepStageUpdate copies the bundle into the release store.
//
// Its compensation is what makes the whole operation safe: it returns the
// release pointer and the `current` symlink to whatever they were when the
// operation began. Because compensation runs newest-first, this runs *after*
// the apply steps have undone their own work, which is the right order --
// secrets and configuration revert first, then the pointer.
func stepStageUpdate(d *Deps, from domain.ReleaseRecord, source, staged domain.Release, opts UpdateOptions) engine.Step {
	return engine.Step{
		ID:          "stage-release",
		Description: "stage release " + staged.Version().String(),
		Idempotent:  true,
		OnFailure:   engine.Compensate,
		Timeout:     15 * time.Minute,
		Check: func(ctx context.Context, st *engine.State) (bool, error) {
			existing, err := release.Load(staged.Root)
			if err != nil {
				return false, nil // not staged yet
			}
			if atomicfs.SameDigest(existing.Digest, staged.Digest) {
				return true, nil // already staged, byte for byte
			}
			// Unreachable: resolveUpdateTarget rejects this before the
			// operation starts. Kept as defence in depth, because
			// silently overwriting a release directory would break the
			// digest identity everything else depends on.
			return false, domain.ValidationError(domain.ErrDigestMismatch,
				"release %s is already installed with a different digest", staged.Version())
		},
		Execute: func(ctx context.Context, st *engine.State) error {
			ref, err := ports.ParseRef(opts.Ref)
			if err != nil {
				return err
			}

			// Staged into a hidden sibling and renamed into place. A
			// crash mid-extraction otherwise leaves a partial tree at
			// the digest-addressed path -- and if that partial tree
			// happens to load, the retry refuses it as "installed with
			// a different digest", an error whose only remedy is
			// hand-deleting a directory everything else treats as
			// immutable.
			parent := filepath.Dir(staged.Root)
			if err := atomicfs.MkdirAll(parent, 0o755); err != nil {
				return err
			}

			// Staging dirs from earlier crashes are this operation's
			// own debris, removed under the same deployment lock that
			// wrote them. Moved-aside debris trees are exempt: they
			// are kept for inspection (bounded to one, below), and a
			// back-to-back scheduled update must not erase the one
			// thing left to diagnose a corrupted release with.
			stale, _ := filepath.Glob(filepath.Join(parent, ".staging-*"))
			for _, dir := range stale {
				if strings.HasPrefix(filepath.Base(dir), ".staging-debris-") {
					continue
				}
				_ = atomicfs.RemoveAll(dir)
			}

			// A tree at the final path reached Execute only because
			// Check's release.Load failed -- usually a partial
			// extraction, but a transient I/O or permission failure
			// reads the same way, and deleting an operator's release
			// on that evidence would be irreversible. It is moved aside
			// for inspection, replacing any older debris, so exactly
			// one such tree is kept; the installed release is never
			// moved, since moving the live root aside on a transient
			// read failure would leave `current` dangling.
			found, aside, err := d.clearUnreadable(ctx, staged.Root, from.Root)
			if err != nil {
				return err
			}
			if found {
				// A fetch of this version moved its copy in since
				// Check: Verify compares it.
				return nil
			}
			if aside != "" {
				st.Warn("moved an unreadable tree at %s aside as %s; it is kept until "+
					"the next tree needs moving aside", staged.Root, filepath.Base(aside))
			}

			tmp, err := os.MkdirTemp(parent, ".staging-")
			if err != nil {
				return domain.Internal(err, "cannot create a staging directory in %s", parent)
			}
			defer func() { _ = atomicfs.RemoveAll(tmp) }()

			if _, err := d.Source.Fetch(ctx, ref, tmp); err != nil {
				return err
			}
			// MkdirTemp creates 0700; the release store is 0755, as
			// CopyTree and ExtractTarZst would have made the final
			// path themselves.
			if err := atomicfs.ChmodDir(tmp, 0o755); err != nil {
				return domain.Internal(err, "cannot set mode on the staged release")
			}
			// Every directory entry inside the tree, then the tree's
			// own entry. File contents were fsynced as they were
			// written; without the directory half a power cut can
			// keep the promoted root while losing entries inside it
			// -- a tree the digest blessed, minus files.
			atomicfs.SyncTree(tmp)
			if err := os.Rename(tmp, staged.Root); err != nil {
				// A fetch of this version moved its copy in while this
				// one fetched: Verify compares it.
				if _, loadErr := release.Load(staged.Root); loadErr != nil {
					return domain.Internal(err, "cannot move the staged release into place")
				}
			}
			atomicfs.SyncDir(parent)
			return nil
		},
		Verify: func(ctx context.Context, st *engine.State) error {
			// The copy must be faithful. The digest covers contents,
			// paths and the executable bit, so a hook that lost its
			// exec bit in transit fails here rather than at the
			// moment it is run.
			landed, err := release.Load(staged.Root)
			if err != nil {
				return err
			}
			if !atomicfs.SameDigest(landed.Digest, source.Digest) {
				return domain.ValidationError(domain.ErrDigestMismatch,
					"the staged release does not match the bundle it came from").
					WithHint("expected %s, got %s",
						shortDigest(source.Digest), shortDigest(landed.Digest))
			}
			return nil
		},
		Compensate: func(ctx context.Context, st *engine.State) error {
			// The staged directory is deliberately left in place: it
			// is immutable and digest-addressed, and removing it
			// would destroy evidence an operator may want. `release
			// prune` reclaims it later.
			if from.IsZero() {
				// Nothing was current before this operation, so
				// there is nothing to restore the pointer to.
				st.Warn("no previous release to restore; run `morzer doctor` to check what is running")
				return nil
			}
			if err := d.State.SetCurrentRelease(ctx, from); err != nil {
				return err
			}
			// A record from before roots were recorded names its
			// release only through the link, and the link has not
			// moved: record-state moves it, and record-state did not
			// run. Replacing it from an empty root failed instead.
			if from.Root == "" {
				return nil
			}
			return atomicfs.ReplaceSymlink(from.Root, d.Paths.CurrentLink())
		},
	}
}

// stepRestorePoint does nothing on the way forward. Its compensator is the one
// that brings the previous release's services back up.
//
// A step of its own because a compensator runs only when its step ran. The
// staging step, where this used to live, is skipped when the release is already
// in the store -- every `update --to`, and so every unattended install of what
// the channel staged -- and the restore was skipped with it. Placed before
// staging, so it is compensated after everything else: the configuration and
// secrets are back by then (restorePreviousRuntime).
//
// The services come back under the recorded profile, never a one-run
// `--profile`: the previous release need not declare that one (#286).
//
// force re-creates every container as they come back, which a profile change
// needs: the containers it started read the new profile's rendered files.
//
// installation is what the release comes back with, asked for when the
// restore runs.
//
// undo names the operation whose render keeps its copies on disk, for a resume
// whose own render never ran (putBackKept).
func stepRestorePoint(d *Deps, installation func(context.Context) (domain.Installation, error),
	from domain.ReleaseRecord, force bool, undo string) engine.Step {
	return engine.Step{
		ID:          "restore-point",
		Description: "keep " + from.Version.String() + " to bring back on failure",
		Idempotent:  true,
		OnFailure:   engine.Abort,
		Execute:     func(context.Context, *engine.State) error { return nil },
		Compensate: func(ctx context.Context, st *engine.State) error {
			if err := d.putBackKept(ctx, st, undo); err != nil {
				return err
			}
			inst, err := installation(ctx)
			if err != nil {
				return err
			}
			return d.restorePreviousRuntime(ctx, st, inst, from, force)
		},
	}
}

// shortDigest trims a digest for a message. The full value is in the journal.
func shortDigest(d string) string {
	const prefix = "sha256:"
	if len(d) > len(prefix)+16 {
		return d[:len(prefix)+16] + "…"
	}
	return d
}

// stepPruneReleases reclaims what a fast rebuild loop accumulates.
//
// Last, and non-fatal. It runs after the release is current and after the
// parameters are retired, so what it prunes is decided against final state --
// and a failure to reclaim disk must never fail an update that has already
// converged. The engine's Continue is exactly that: the operation carries on and
// the journal keeps the reason.
func stepPruneReleases(d *Deps) engine.Step {
	return engine.Step{
		ID:          "prune-releases",
		Description: "prune old releases",
		Idempotent:  true,
		OnFailure:   engine.Continue,
		// Directories and then their images, and removing an image's last
		// name deletes its layers, which for a large one takes minutes.
		Timeout: 30 * time.Minute,
		Execute: func(ctx context.Context, st *engine.State) error {
			// As recorded now, not as the update read it before the lock:
			// a `config unset update.prune_releases` that landed while it
			// fetched keeps every release (#718).
			now, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return err
			}
			if !now.IsDev() && !now.Update.PruneReleases {
				st.Detail("update.prune_releases is off")
				return nil
			}
			res, err := PruneReleases(ctx, d, 0, false)
			if err != nil {
				return err
			}
			if len(res.Removed) == 0 {
				st.Detail("nothing to prune")
				return nil
			}
			st.Detail("removed %v", res.Removed)
			if len(res.Images.Removed) > 0 {
				st.Detail("removed %d image(s): %v", len(res.Images.Removed), res.Images.Removed)
			}
			for _, k := range res.Images.Kept {
				st.Detail("kept image %s: %s", k.Ref, k.Why)
			}
			// A warning, because the cause outlives this update: until
			// it is fixed, no update on this machine removes images.
			if res.Images.Skipped != "" {
				st.Warn("removed no images: %s", res.Images.Skipped)
			}
			return nil
		},
	}
}

// restorePreviousRuntime brings the release that was running back up, when the
// update got as far as replacing its containers. When it stopped earlier, the
// previous release is still up and only its secrets are put back, if
// render-secrets' compensator kept the new release's for those containers: the
// new release may not declare one they read (RFC 0001 decision 25).
//
// Compensation used to put back only files, so a failed update left the new
// release's containers running against the old release's configuration until
// somebody ran `apply` -- on an unattended machine, until the next boot (RFC
// 0001 §9, decision 19). Here, from the restore point's compensator, which
// runs after every later step's: the configuration compensator has put the old
// files back by now, and the old release's secrets are rendered over the new
// release's before its services start; rendering prunes any file the old
// release does not declare.
//
// Never reached past a point of no return: the engine does not compensate the
// steps before one, and the restore point is one of them.
//
// An error here is a compensation that did not complete, which ends the update
// at requires-manual-intervention with both failures in its error.
func (d *Deps) restorePreviousRuntime(
	ctx context.Context, st *engine.State, inst domain.Installation, from domain.ReleaseRecord, force bool,
) error {
	if _, touched := st.Get(keyServicesTouched); !touched {
		if _, kept := st.Get(keySecretsKept); kept {
			st.Detail("putting back the secrets of %s", from.Version)
			_, err := d.renderReleaseSecrets(ctx, from)
			return err
		}
		return nil
	}
	if _, stale := st.Get(keyConfigNotRestored); stale {
		return domain.InstallationError(nil,
			"not bringing %s back up: its configuration could not be put back", from.Version)
	}
	st.Detail("bringing %s back up", from.Version)

	previous, err := d.renderReleaseSecrets(ctx, from)
	if err != nil {
		return err
	}
	cfg, err := d.runtimeConfig(previous, inst, nil)
	if err != nil {
		return err
	}
	// Reconnected first: a start that failed half-way may have left a
	// container disconnected from a network the previous release re-creates,
	// and the daemon refuses to disconnect it twice (#474).
	if err := d.up(ctx, cfg, ports.UpOptions{
		Wait:          true,
		WaitTimeout:   5 * time.Minute,
		RemoveOrphans: true,
		ForceRecreate: force,
		Reconnect:     true,
	}); err != nil {
		return err
	}

	specs, err := d.checkSpecs(inst, previous, nil, st.OpID, st.OpType)
	if err != nil {
		return err
	}
	if len(specs) == 0 {
		return nil
	}
	_, err = d.Health.WaitReady(ctx, specs)
	return err
}

// renderReleaseSecrets renders a release's secrets over the directory its
// containers read, pruning any it does not declare.
func (d *Deps) renderReleaseSecrets(ctx context.Context, rec domain.ReleaseRecord) (domain.Release, error) {
	rel, err := d.resolveCurrentRelease(ctx, rec)
	if err != nil {
		return domain.Release{}, err
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		return domain.Release{}, err
	}
	if _, err := d.RenderSecrets(ctx, schema); err != nil {
		return domain.Release{}, err
	}
	return rel, nil
}
