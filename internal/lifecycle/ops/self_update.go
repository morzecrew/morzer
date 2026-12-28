package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
)

// managerReleasePage is where a release's notes are, by tag.
const managerReleasePage = "https://github.com/morzecrew/morzer/releases/tag/v"

// SelfUpdateOptions is `morzer self-update`.
type SelfUpdateOptions struct {
	// To names the release; empty asks the feed for the newest that
	// publishes an archive for this platform.
	To string

	// From is a directory holding a release's archive for this platform,
	// SHA256SUMS and its signature, read instead of the feed (decision 14).
	From string

	// DryRun verifies and runs the new binary, then stops before any lock
	// is taken and leaves the one at the path alone.
	DryRun bool

	// Timeout bounds the whole command, as --timeout does elsewhere.
	Timeout time.Duration

	// document is the update a desired-state document asks for, nil for an
	// operator's.
	document *documentUpdate
}

// ManagerUpdate is what `self-update` did, or would have done.
type ManagerUpdate struct {
	// Path is the binary replaced: the one this command ran from.
	Path string `json:"path"`
	From string `json:"from"`
	To   string `json:"to"`

	// DevBuild is a running manager with no release version (decision 12).
	DevBuild bool `json:"dev_build"`

	// Updated is the binary at Path replaced. False when nothing newer was
	// found, and on a dry run.
	Updated bool `json:"updated"`
	DryRun  bool `json:"dry_run,omitempty"`

	// URL is the release's page, where its notes are.
	URL string `json:"url"`

	// Installations is every installation whose locks the swap held, or
	// would hold on a dry run.
	Installations []string `json:"installations"`

	// Warnings is what the operator should know and nothing refused: units
	// that run another copy, directories that could not be read, journals
	// that could not be written.
	Warnings []string `json:"warnings,omitempty"`
}

// SelfUpdate replaces the running manager with a published release (RFC 0046
// §5.3).
//
// The binary is verified against the key this one embeds before anything else
// happens to it (decision 6), run before it is trusted to answer for its own
// version (decision 8), and swapped in with one rename while every
// installation's deployment and outbox locks are held, so no operation is in
// flight anywhere on the machine (decision 7).
//
// Each of its steps is published as it starts and ends (spec 0085 row 40),
// a run opened and closed as every operation is, and a dry run publishes the
// plan of them, so a console running it in place draws them as it draws an
// update's.
//
// On Windows a swap ends with each installation's catch-up, once the locks
// are released and the run is closed: see catchUpAfterSwap.
func SelfUpdate(ctx context.Context, d *Deps, opts SelfUpdateOptions) (ManagerUpdate, error) {
	st := &selfUpdateSteps{d: d, opID: d.newOpID(), dryRun: opts.DryRun}
	out, err := selfUpdate(ctx, d, opts, st)
	if err != nil && opts.document != nil {
		opts.document.stopped = st.at - 1
	}
	st.end(err)
	st.close(err)
	if err == nil && out.Updated {
		out.Warnings = append(out.Warnings, d.catchUpAfterSwap(ctx, out.Installations)...)
	}
	return out, err
}

// catchUpAfterSwap has each installation's supervisor start, once, each
// scheduled job that came due since its last run, as the start at boot does
// once it converges (#826). On Windows the swap is two renames, and a task
// whose trigger fires between them finds no morzer.exe and fails to start;
// no task sets StartWhenAvailable, so Task Scheduler leaves it to its next
// trigger. It runs after the swap's locks are released, since each job takes
// them, and is not bounded by --timeout, as the start at boot's is not. What
// it cannot do is a warning: the swap succeeded.
func (d *Deps) catchUpAfterSwap(ctx context.Context, products []string) []string {
	if d.platform() != "windows" || d.SupervisorFor == nil || d.StateFor == nil {
		return nil
	}
	var warnings []string
	for _, product := range products {
		scoped := d.forInstallation(product)
		scoped.Supervisor = d.SupervisorFor(scoped.Paths)
		c, ok := scoped.Supervisor.(ports.CatchUp)
		if !ok {
			continue
		}
		inst, err := scoped.State.LoadInstallation(ctx)
		if err == nil {
			var ran []string
			ran, err = c.CatchUp(ctx, scoped.unitParams(ctx, inst))
			if len(ran) > 0 && d.Bus != nil {
				d.Bus.Publish(events.Message(events.LevelInfo, "caught up %s's %s", product, strings.Join(ran, ", ")))
			}
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot start %s's scheduled tasks that came due during the swap: %s; "+
				"`morzer --product %s apply --startup` starts them", product, domain.AsError(err).Message, product))
		}
	}
	return warnings
}

func selfUpdate(ctx context.Context, d *Deps, opts SelfUpdateOptions, st *selfUpdateSteps) (ManagerUpdate, error) {
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}
	// Intel Macs are not supported (RFC 0055 decision 12).
	if platform := runtime.GOOS + "/" + runtime.GOARCH; !slices.Contains(domain.ManagerBuilds, platform) {
		return ManagerUpdate{}, domain.ValidationError(ports.ErrManagerNotPublished,
			"no manager release is published for %s, only %s", platform, domain.JoinAnd(domain.ManagerBuilds))
	}
	if d.ManagerUnpacker == nil {
		return ManagerUpdate{}, domain.Internal(nil, "this build cannot replace itself")
	}
	// A relative path is the fallback for a binary that could not find
	// itself, and replacing it would replace a file in the working directory.
	if !filepath.IsAbs(d.ManagerPath) {
		return ManagerUpdate{}, domain.Internal(nil, "cannot tell which file this manager runs from, so cannot replace it").
			WithHint("run it by its absolute path")
	}
	running := d.ManagerVersion
	out := ManagerUpdate{
		Path:     d.ManagerPath,
		From:     running.String(),
		DevBuild: !running.GreaterThan(domain.MustParseVersion("0.0.0")),
		DryRun:   opts.DryRun,
		// A list, never null, for a script reading it.
		Installations: []string{},
	}

	// Both refusals come before anything is downloaded.
	if out.DevBuild && opts.To == "" && opts.From == "" {
		return out, domain.Usage("this is a dev build, with no version to compare with the newest release").
			WithHint("name the release to install with --to")
	}
	dir := filepath.Dir(d.ManagerPath)

	// A dev build has no version to ask the file for again under the
	// locks, so it is held to being the same file (decision 12): read
	// before anything else, so nothing that finished meanwhile is taken
	// for where it started.
	var startDigest string
	if out.DevBuild {
		var err error
		if startDigest, err = atomicfs.DigestFile(d.ManagerPath); err != nil {
			return out, err
		}
	}

	target, err := d.selfUpdateTarget(ctx, opts, &out)
	if err != nil {
		return out, err
	}
	st.desc = "update morzer to " + target.String()
	if !out.DevBuild {
		named := opts.To != "" || opts.From != ""
		switch {
		case named && target.LessThan(running):
			return out, domain.ValidationError(nil,
				"%s is older than this manager, %s, and self-update only moves forward", target, running).
				WithHint("%s, and an older manager refuses state a newer one has moved to a newer schema; "+
					"see Upgrading the manager", d.reinstallManager(target, dir, filepath.Base(d.ManagerPath)))
		case !target.GreaterThan(running):
			// Nothing to do is not a failure: a current machine
			// is the ordinary case.
			return out, nil
		}
	}
	if err := canWriteIn(dir); err != nil {
		return out, domain.ValidationError(errors.Join(errManagerNotWritable, err), "%s is not writable by this user", dir).
			WithHint("%s", d.elevationHint(opts, target))
	}

	if opts.document != nil {
		// A document's update that finds a lock held is tried again at
		// the next tick, as soon as ten seconds later: asked before the
		// download too, so a long operation does not have each tick
		// download the release.
		inv, err := DiscoverProducts(d.Paths.Root())
		if err != nil {
			return out, err
		}
		release, err := d.lockForSwap(ctx, inv.Products, nil, d.now(), opts, target)
		if err != nil {
			return out, err
		}
		release()
	}

	src := opts.From
	if src == "" {
		work, err := os.MkdirTemp("", "morzer-self-update-")
		if err != nil {
			return out, domain.Internal(err, "cannot make a directory to download into")
		}
		defer func() { _ = os.RemoveAll(work) }()
		if d.ManagerFeed == nil {
			return out, domain.Internal(nil, "this build has no release feed to download from")
		}
		st.begin(stepDownload)
		if err := d.ManagerFeed.Download(ctx, target, work); err != nil {
			return out, err
		}
		src = work
	}

	// Beside the running binary, so the swap is a rename within one
	// directory and atomic.
	staged := filepath.Join(dir, fmt.Sprintf(".morzer.self-update.%d", os.Getpid()))
	_ = os.Remove(staged)
	// swapped is also set when a failed swap leaves the staged binary as
	// the one to put back by hand (RFC 0079 decision 26).
	swapped := false
	defer func() {
		if !swapped {
			_ = os.Remove(staged)
		}
	}()
	st.begin(stepVerify)
	if err := d.ManagerUnpacker.Unpack(ctx, src, target, staged); err != nil {
		return out, err
	}
	st.begin(stepRun)
	reported, err := d.ManagerUnpacker.Version(ctx, staged)
	if err != nil {
		return out, err
	}
	if !reported.Equal(target) {
		return out, domain.ValidationError(nil,
			"the downloaded binary reports %s, not %s, so it is not the release it was fetched as", reported, target).
			WithHint("do not install it; check the release page: %s", out.URL)
	}

	inv, err := DiscoverProducts(d.Paths.Root())
	if err != nil {
		return out, err
	}
	out.Installations = append(out.Installations, inv.Products...)
	for _, product := range inv.Undecidable {
		out.Warnings = append(out.Warnings, fmt.Sprintf("%s cannot be read by this process, so the swap "+
			"does not hold its locks; if it is an installation, re-run as root",
			d.Paths.For(product).EtcDir))
	}
	out.Warnings = append(out.Warnings, d.unitsElsewhere(ctx, inv.Products)...)

	if opts.DryRun {
		st.end(nil)
		st.plan(opts.From != "")
		return out, nil
	}

	if opts.document != nil {
		if err := opts.document.prove(ctx, d, staged, inv.Products); err != nil {
			return out, err
		}
	}

	st.begin(stepLock)
	// Two self-updates must not both pass the check below before either
	// renames, and with no installation on the machine no other lock
	// stands between them. install.sh and install.ps1 take this lock too.
	releaseDir, err := lock.Directory(dir)
	if err != nil {
		if errors.Is(err, domain.ErrLocked) {
			return out, domain.Locked("another self-update or install is replacing %s", d.ManagerPath).
				WithHint("wait for it to finish, then run `%s version`", d.ManagerPath)
		}
		return out, err
	}
	defer func() { _ = releaseDir() }()

	opIDs := make(map[string]string, len(inv.Products))
	for _, product := range inv.Products {
		opIDs[product] = d.newOpID()
	}
	started := d.now()
	release, err := d.lockForSwap(ctx, inv.Products, opIDs, started, opts, target)
	if err != nil {
		return out, err
	}
	defer release()
	if opts.document != nil {
		if err := opts.document.unchanged(ctx, d); err != nil {
			return out, err
		}
	}

	st.begin(stepSwap)
	// Another self-update may have finished since this one started.
	if out.DevBuild {
		now, err := atomicfs.DigestFile(d.ManagerPath)
		if err != nil {
			return out, err
		}
		if !atomicfs.SameDigest(now, startDigest) {
			return out, domain.ValidationError(nil, "%s changed since this command started", d.ManagerPath).
				WithHint("run `%s version` to see what is installed now", d.ManagerPath)
		}
	} else {
		now, err := d.ManagerUnpacker.Version(ctx, d.ManagerPath)
		if err != nil {
			return out, err
		}
		if !target.GreaterThan(now) {
			return out, domain.ValidationError(errManagerMovedOn,
				"%s is now %s, which another self-update installed since this one started", d.ManagerPath, now).
				WithHint("run `%s version` to see what is installed now", d.ManagerPath)
		}
		// What the swap replaces, which another self-update may have
		// moved on from the version this command started as.
		running, out.From = now, now.String()
	}

	if swapped, err = d.swapManager(staged, d.ManagerPath); err != nil {
		return out, err
	}
	swapped = true
	atomicfs.SyncDir(dir)
	out.Updated = true

	st.begin(stepRecord)
	// While the locks are still held, so no operation the new manager
	// runs can be journalled before the record of the change (decision 11).
	for _, product := range inv.Products {
		if err := d.journalManagerUpdate(ctx, product, opIDs[product], started, running, target); err != nil {
			logging.FromContext(ctx).Error("cannot journal the manager update", "product", product, "error", err)
			out.Warnings = append(out.Warnings, fmt.Sprintf("%s's journal does not record the update: %s",
				product, domain.AsError(err).Message))
		}
	}
	if opts.document != nil {
		// Under the locks too: once they are free, a scheduled job of the
		// new manager may move the state to a schema this one cannot write.
		if err := opts.document.record(ctx); err != nil {
			out.Warnings = append(out.Warnings, "cannot record that the document's update of morzer was made: "+
				domain.AsError(err).Message)
		}
	}
	return out, nil
}

// lockForSwap is lockEveryInstallation, saying what a user who cannot take the
// locks may run instead.
func (d *Deps) lockForSwap(
	ctx context.Context, products []string, opIDs map[string]string, started time.Time, opts SelfUpdateOptions, target domain.Version,
) (func(), error) {
	release, err := d.lockEveryInstallation(ctx, products, opIDs, started)
	if errors.Is(err, fs.ErrPermission) {
		// An installation's locks are root's, and a user who installed
		// a copy of their own reaches them before anything says why.
		return release, domain.ValidationError(errors.Join(errManagerNotWritable, err),
			"this user cannot take the locks of the installations on this machine").
			WithHint("%s", d.elevationHint(opts, target))
	}
	return release, err
}

// errManagerNotWritable marks a self-update this user may not make.
var errManagerNotWritable = errors.New("not this user's to replace")

// errManagerMovedOn marks a manager another self-update replaced meanwhile.
var errManagerMovedOn = errors.New("already replaced")

// renameManager is the rename a swap makes: a variable so a test can make one
// fail.
var renameManager = atomicfs.Rename

// swapManager puts the staged binary at path. On Linux and a Mac one rename
// replaces it, running or not. Windows lets a running executable be renamed
// but never replaced or deleted, so there the running one is moved aside to
// path+".old" first, which the next start removes (RFC 0079 decision 8). A
// failed second rename is undone, so the old binary keeps its path; an undo
// that fails too leaves both files and says how to put one back (decision
// 26), and kept reports that the staged binary must stay.
func (d *Deps) swapManager(staged, path string) (kept bool, err error) {
	if d.platform() != "windows" {
		if err := renameManager(staged, path); err != nil {
			return false, domain.Internal(err, "cannot replace %s", path)
		}
		return false, nil
	}
	old := path + ".old"
	// One the last self-update moved aside, left by a manager still
	// running it then; the next start removes it, unless it still runs.
	// Windows refuses to delete a running image with access denied, and a
	// file held open without sharing its deletion with a sharing violation
	// (measured on Windows 11): waiting ends either. An access list that
	// denies it reads as the first, and the hint names it.
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		if !errors.Is(err, fs.ErrPermission) && !atomicfs.HeldOpen(err) {
			return false, domain.Internal(err, "cannot remove %s, which the last self-update moved aside", old).
				WithHint("check what %s is and that an administrator may delete it, then run self-update again", old)
		}
		return false, domain.Locked("cannot remove %s, which the last self-update moved aside: %v", old, err).
			WithHint("a manager started before that update is still running it, or something holds it open: " +
				"wait for it to end, then run self-update again; if nothing holds it, check that an administrator may delete it")
	}
	if err := renameManager(path, old); err != nil {
		return false, domain.Internal(err, "cannot move %s aside to %s", path, old)
	}
	if err := renameManager(staged, path); err != nil {
		if undo := renameManager(old, path); undo != nil {
			return true, domain.Internal(err, "cannot put the new manager at %s, and cannot put the old one back from %s either: %v",
				path, old, undo).
				WithHint("no task can start the manager until a binary is back at %s: rename %s to %s%s. "+
					"The new binary is %s", path, old, filepath.Base(path), orInstallPs1(filepath.Dir(path), filepath.Base(path)), staged)
		}
		return false, domain.Internal(err, "cannot put the new manager at %s; the one it replaced is back in place", path)
	}
	return false, nil
}

// reinstallManager is how to install release v of the manager as name in dir
// by hand: install.ps1 on Windows, install.sh elsewhere.
func (d *Deps) reinstallManager(v domain.Version, dir, name string) string {
	if d.platform() == "windows" {
		if orInstallPs1(dir, name) == "" {
			return fmt.Sprintf("moving back is putting release %s's morzer.exe in %s as %s by hand, from a terminal "+
				"opened with Run as administrator; install.ps1 writes morzer.exe, into a folder with no ; or %%", v, dir, name)
		}
		return fmt.Sprintf("moving back is a re-run of install.ps1 with -Version %s -Dir %s, from a terminal opened "+
			"with Run as administrator", v, domain.PowerShellQuote(dir))
	}
	return fmt.Sprintf("moving back is a re-run of install.sh with --version %s --dir %s", v, domain.ShellQuote(dir))
}

// orInstallPs1 offers install.ps1 as a way to put a manager back as name in
// dir, where it can: it writes morzer.exe, into a folder with no ; or %.
func orInstallPs1(dir, name string) string {
	if !strings.EqualFold(name, "morzer.exe") || strings.ContainsAny(dir, ";%") {
		return ""
	}
	return ", or run install.ps1 again with -Dir " + domain.PowerShellQuote(dir)
}

// What a self-update does, in the order it does it (spec 0085 row 40).
const (
	stepDownload = iota
	stepVerify
	stepRun
	stepLock
	stepSwap
	stepRecord
)

var selfUpdateStepList = [...]events.PlanStep{
	stepDownload: {ID: "download", Description: "download the release"},
	stepVerify:   {ID: "verify", Description: "check the signed checksums"},
	stepRun:      {ID: "run", Description: "run it once"},
	stepLock:     {ID: "lock", Description: "hold every installation's lock"},
	stepSwap:     {ID: "swap", Description: "put it in place"},
	stepRecord:   {ID: "record", Description: "record it on each installation"},
}

// selfUpdateSteps publishes a self-update's steps: the kinds update's engine
// publishes, under one operation id, so nothing new is asked of a reader.
type selfUpdateSteps struct {
	d       *Deps
	opID    string
	open    int // the step published as running, plus one; 0 for none
	at      int // the step reached, plus one, published or not; 0 for none
	started time.Time
	// dryRun publishes a plan, not a run; desc names the run, and opened is
	// when it was opened, at its first step: one that finds nothing newer
	// runs no step and opens nothing.
	dryRun bool
	desc   string
	opened time.Time
}

// begin ends the step running, as succeeded, and starts step i.
func (s *selfUpdateSteps) begin(i int) {
	s.end(nil)
	s.at = i + 1
	if s.d.Bus == nil {
		return
	}
	if !s.dryRun && s.opened.IsZero() {
		// The list a reader draws before any step starts, as an update's.
		descs := make([]string, len(selfUpdateStepList))
		for j, step := range selfUpdateStepList {
			descs[j] = step.Description
		}
		s.opened = s.d.now()
		s.d.Bus.Publish(events.OperationStarted(s.opID, domain.OpTypeManagerUpdate, s.desc, descs, false))
	}
	step := selfUpdateStepList[i]
	s.open, s.started = i+1, s.d.now()
	s.d.Bus.Publish(events.StepStarted(s.opID, step.ID, step.Description, i, len(selfUpdateStepList)))
}

// close closes the run begin opened, failed with err when there is one.
func (s *selfUpdateSteps) close(err error) {
	if s.d.Bus == nil || s.opened.IsZero() {
		return
	}
	status, failure := domain.StatusSucceeded, (*domain.Error)(nil)
	if err != nil {
		status, failure = domain.StatusFailed, domain.AsError(err)
	}
	s.d.Bus.Publish(events.OperationFinished(s.opID, domain.OpTypeManagerUpdate, status, s.d.now().Sub(s.opened), failure))
}

// end ends the step running, failed with err when there is one.
func (s *selfUpdateSteps) end(err error) {
	if s.open == 0 {
		return
	}
	step := selfUpdateStepList[s.open-1]
	s.open = 0
	status, failure := domain.StepSucceeded, (*domain.Error)(nil)
	if err != nil {
		status, failure = domain.StepFailed, domain.AsError(err).WithOp(s.opID, step.ID)
	}
	s.d.Bus.Publish(events.StepFinished(s.opID, step.ID, status, s.d.now().Sub(s.started), failure))
}

// plan is a dry run's plan of what the self-update would do: every step, the
// download but where --from names the files.
func (s *selfUpdateSteps) plan(from bool) {
	if s.d.Bus == nil {
		return
	}
	steps := slices.Clone(selfUpdateStepList[:])
	for i := range steps {
		steps[i].WillRun = true
	}
	if from {
		steps[stepDownload].WillRun, steps[stepDownload].Reason = false, "--from names the files"
	}
	s.d.Bus.Publish(events.Plan(s.opID, domain.OpTypeManagerUpdate, steps))
}

// selfUpdateTarget is the release to install: the one --from carries, the one
// --to names, or the newest published with an archive for this platform.
func (d *Deps) selfUpdateTarget(ctx context.Context, opts SelfUpdateOptions, out *ManagerUpdate) (domain.Version, error) {
	var target domain.Version
	if opts.To != "" {
		v, err := domain.ParseVersion(opts.To)
		if err != nil {
			return target, err
		}
		target = v
	}
	switch {
	case opts.From != "":
		carried, err := d.ManagerUnpacker.Target(opts.From)
		if err != nil {
			return target, err
		}
		if !target.IsZero() && !carried.Equal(target) {
			return target, domain.Usage("--to %s does not match %s, the release in %s", target, carried, opts.From).
				WithHint("leave out --to; the files decide the release")
		}
		target = carried
	case target.IsZero():
		if d.ManagerFeed == nil {
			return target, domain.Internal(nil, "this build has no release feed to ask")
		}
		// The newest this platform has an archive for, which Download
		// can fetch: a newer one without it is refused there.
		host := d.host()
		_, newest, err := d.ManagerFeed.Newest(ctx, host.Platform, host.Architecture)
		if err != nil {
			return target, err
		}
		target, out.URL = newest.Version, newest.URL
	}
	out.To = target.String()
	if out.URL == "" {
		out.URL = managerReleasePage + out.To
	}
	return target, nil
}

// lockEveryInstallation takes each installation's deployment and outbox locks
// without waiting, and refuses on the first that is held, naming it.
func (d *Deps) lockEveryInstallation(ctx context.Context, products []string, opIDs map[string]string, started time.Time) (func(), error) {
	var held []func() error
	release := func() {
		for i := len(held) - 1; i >= 0; i-- {
			if err := held[i](); err != nil {
				logging.FromContext(ctx).Error("cannot release a lock", "error", err)
			}
		}
	}
	if len(products) > 0 && d.LockerFor == nil {
		return release, domain.Internal(nil, "this build cannot lock another installation")
	}
	for _, product := range products {
		paths := d.Paths.For(product)
		locker := d.LockerFor(paths)
		for _, name := range []string{"deployment", outboxLock} {
			var abandoned ports.LockOwner
			rel, err := locker.Acquire(ctx, name, ports.LockOptions{Owner: ports.LockOwner{
				PID:         os.Getpid(),
				OperationID: opIDs[product],
				Type:        string(domain.OpTypeManagerUpdate),
				StartedAt:   domain.NewTime(started),
			}, Abandoned: &abandoned})
			if err != nil {
				release()
				e := domain.AsError(err)
				e.Message = fmt.Sprintf("cannot replace the manager while %s is busy: %s", product, e.Message)
				return func() {}, e
			}
			held = append(held, rel)
			if name == "deployment" && d.StateFor != nil {
				d.interruptAbandonedTask(ctx, d.StateFor(paths), abandoned)
			}
		}
	}
	return release, nil
}

// unitsElsewhere names the installations whose units run a different copy of
// the manager, which replacing this one leaves where they are (decision 13).
func (d *Deps) unitsElsewhere(ctx context.Context, products []string) []string {
	if d.Supervisor == nil {
		return nil
	}
	var out []string
	for _, product := range products {
		paths, err := d.Supervisor.UnitsManagerPaths(ctx, product)
		if err != nil {
			out = append(out, fmt.Sprintf("cannot read which binary %s's units run: %s",
				product, domain.AsError(err).Message))
			continue
		}
		for _, path := range paths {
			// The running binary's path is resolved, and a unit may
			// name a link to it.
			if resolved, err := filepath.EvalSymlinks(path); err == nil {
				path = resolved
			}
			if path != d.ManagerPath {
				out = append(out, fmt.Sprintf("%s's units run %s, not %s, and stay on it; "+
					"update that copy with `%s self-update`", product, path, d.ManagerPath, path))
			}
		}
	}
	return out
}

func (d *Deps) journalManagerUpdate(ctx context.Context, product, opID string, started time.Time, from, to domain.Version) error {
	if d.StateFor == nil {
		return domain.Internal(nil, "this build cannot read installation state")
	}
	state := d.StateFor(d.Paths.For(product))
	// The ID is a convenience to a reader; an installation whose state does
	// not load still gets the record.
	inst, _ := state.LoadInstallation(ctx)
	return state.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion:  domain.OperationSchemaVersion,
		ID:             opID,
		Type:           domain.OpTypeManagerUpdate,
		Status:         domain.StatusSucceeded,
		From:           from,
		To:             to,
		StartedAt:      domain.NewTime(started),
		FinishedAt:     domain.NewTime(d.now()),
		ManagerVersion: from.String(),
		InstallationID: inst.ID,
		Flags:          map[string]string{"path": d.ManagerPath},
	})
}

// canWriteIn asks the filesystem rather than the mode bits, which say nothing
// about a read-only mount or an ACL.
func canWriteIn(dir string) error {
	f, err := os.CreateTemp(dir, ".morzer.self-update.probe.")
	if err != nil {
		return err
	}
	_ = f.Close()
	return os.Remove(f.Name())
}

// elevationHint is how to run this again as root. Only with this copy when
// only root can replace it: `sudo` on a copy another user can replace runs as
// root whatever that user puts there, so then it is how to install one for
// root instead.
func (d *Deps) elevationHint(opts SelfUpdateOptions, target domain.Version) string {
	// Windows has no sudo to name: an elevated terminal is how (RFC 0079
	// decision 11).
	if d.platform() == "windows" {
		return "run it again from a terminal opened with Run as administrator"
	}
	// A user installation is its user's, so never root's to update: `sudo`
	// with its --root would write root's files into the user's tree.
	if d.Paths.UserLayout() {
		return fmt.Sprintf("install the manager for yourself instead with `curl -fsSL "+
			"https://morzecrew.github.io/morzer/install.sh | sh -s -- --version %s --dir ~/.local/bin`, then run "+
			"`init --repair` with that copy", target)
	}
	// Root alone, whatever layout: sudo runs this copy as root.
	who, err := d.replaceableByOthers(d.ManagerPath, 0)
	if err == nil && who == "" {
		return "re-run with elevation: " + sudoSelfUpdate(d.ManagerPath, d.Paths.Root(), opts)
	}
	if err != nil {
		who = fmt.Sprintf("%s cannot be checked: %s", d.ManagerPath, domain.AsError(err).Message)
	}
	return fmt.Sprintf("do not run this copy with sudo, since %s. Install the manager for root instead: "+
		"curl -fsSL https://morzecrew.github.io/morzer/install.sh | sudo sh -s -- --version %s", who, target)
}

// sudoSelfUpdate is the command to run instead; this one never escalates
// itself (decision 9). It keeps the root this one ran under, so the run with
// elevation locks and journals the same installations.
func sudoSelfUpdate(path, root string, opts SelfUpdateOptions) string {
	cmd := "sudo " + domain.ShellQuote(path) + " self-update"
	if root != "" {
		cmd += " --root " + domain.ShellQuote(root)
	}
	if opts.DryRun {
		cmd += " --dry-run"
	}
	if opts.Timeout > 0 {
		cmd += " --timeout " + opts.Timeout.String()
	}
	if opts.To != "" {
		cmd += " --to " + domain.ShellQuote(opts.To)
	}
	if opts.From != "" {
		cmd += " --from " + domain.ShellQuote(opts.From)
	}
	return cmd
}
