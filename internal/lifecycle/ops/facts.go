package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Facts going back to the authority (RFC 0057 §5.10).
//
// A release names a task whose stdout is what the authority needs to know
// about this machine: a public key, the address it is reached at. After a
// successful operation that can change those, the task runs, and its output
// is encrypted to `sync.recipient` and signed with the machine key. The pair is
// kept here, and every row publish writes it beside the row, before the row
// that names its digest (decision 28).
//
// **A facts run never fails what came before it.** It runs after an operation
// has finished, as a statement is filed after one: a task that will not run is
// a gap in what the authority knows, recorded in the row's facts_problem, and
// the previous facts stay.

// FactsRun is what the facts run after an operation did: the `facts` of that
// operation's `--json` result (#490).
type FactsRun struct {
	// Ran is false for a run that gave way: to a stopped installation, or
	// to another refresh or operation holding the lock.
	Ran bool `json:"ran"`
	OK  bool `json:"ok"`
	// Ms is how long the task's own operation took.
	Ms int64 `json:"ms"`
	// Problem is why the previous facts stay, as the row's facts_problem
	// says it, that the run was interrupted, or that what it made was not
	// kept; empty when OK. Always present, as the four fields are.
	Problem string `json:"problem"`
}

// refreshFactsAfter refreshes the facts after an operation that succeeded and
// changed something, and does nothing after any other. Nil when it did nothing
// or this machine makes no facts.
func (d *Deps) refreshFactsAfter(ctx context.Context, opts Options, rec domain.OperationRecord, err error) *FactsRun {
	if err == nil && !opts.DryRun && rec.Status == domain.StatusSucceeded {
		return d.refreshFacts(ctx, false)
	}
	return nil
}

// refreshFactsBeforePublish runs the facts task before a `fleet publish`, for a
// release that asks for it with `published.refresh: publish` (#353), unless
// the facts kept are younger than the `refresh_every` it declares (#647). Like
// a run after an operation, it gives way to a held lock, and a failure leaves
// the previous facts with the reason in facts_problem.
//
// What it asks is read from the manifest alone, without hashing the release,
// since most publishes run no refresh (#724).
func (d *Deps) refreshFactsBeforePublish(ctx context.Context) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return
	}
	root, err := d.currentReleaseRoot(current)
	if err != nil {
		return
	}
	manifest, err := release.LoadManifest(filepath.Join(root, release.ManifestFileName))
	if err == nil && manifest.Published.RefreshesBeforePublish() &&
		!d.factsYoungerThan(inst, manifest.Published.RefreshEvery) {
		d.refreshFacts(ctx, true)
	}
}

// factsYoungerThan reports whether a run printed the facts the machine keeps
// less than every ago, facts it still offers. Ones a run since failed to
// replace are not, so each publish tries again; nor are any on a clock set
// back past when they were checked.
func (d *Deps) factsYoungerThan(inst domain.Installation, every *domain.Duration) bool {
	f := inst.Sync.Facts
	if every == nil || f == nil || f.Problem != "" || f.Checked.IsZero() {
		return false
	}
	if age := d.now().Sub(f.Checked.Time); age < 0 || age >= every.Duration() {
		return false
	}
	_, _, ok := d.keptFacts(inst)
	return ok
}

// factsBeforePublishTimeout bounds the facts task a publish runs first. The
// fleet unit gives the whole publish 300 seconds (TimeoutStartSec in the
// systemd adapter), and a task allowed the default ten minutes would leave
// the row unpublished every hour.
const factsBeforePublishTimeout = 3 * time.Minute

// factsPair is the facts kept for the next row publish, as the one file that
// holds both halves.
type factsPair struct {
	Ciphertext []byte `json:"ciphertext"`
	Signature  []byte `json:"signature"`

	// Content is the sha256 of what the task printed. The ciphertext's own
	// digest cannot say the facts are unchanged, since age encryption is
	// randomised, and a run printing the same keeps this pair (#353). Kept
	// here and never in the row.
	Content string `json:"content,omitempty"`

	// Key is the public key that signed the pair, so one signed by a key
	// rotated away is signed again rather than kept.
	Key string `json:"key,omitempty"`
}

// refreshFacts runs the release's facts task, when this machine publishes
// facts at all, after an operation that succeeded. Its caller says so: it is
// called on success paths only, and never under the deployment lock, which the
// task's own operation takes.
//
// One refresh at a time, under a lock of its own, and what it made is
// committed only under the deployment lock, and only if the recipient and the
// release it ran with are still the installation's: another operation may
// have changed either while the task ran.
//
// beforePublish is the run a publish makes first: its task is bounded by
// factsBeforePublishTimeout, and it records nothing when another operation
// holds the lock by then, since waiting would hold the row back for it.
func (d *Deps) refreshFacts(ctx context.Context, beforePublish bool) *FactsRun {
	if d.Signer == nil || d.Locker == nil {
		return nil
	}
	release, err := d.Locker.Acquire(ctx, "facts", ports.LockOptions{
		Owner: ports.LockOwner{PID: os.Getpid(), Type: string(domain.OpTypeTask), StartedAt: domain.NewTime(d.now())},
	})
	if err != nil {
		// A refresh under way makes the facts this one would.
		if inst, _, rel, err := d.taskRelease(ctx, true); err == nil && makesFacts(inst, rel) {
			return &FactsRun{}
		}
		return nil
	}
	defer func() { _ = release() }()

	// Read under the lock, so a stop that landed first is seen here.
	inst, current, rel, err := d.taskRelease(ctx, true)
	if err != nil || !makesFacts(inst, rel) {
		return nil
	}
	if inst.Stopped != nil {
		return &FactsRun{}
	}
	recipient := inst.Sync.Recipient

	var timeout time.Duration
	if beforePublish {
		timeout = factsBeforePublishTimeout
	}
	task := d.runFactsTask(ctx, rel.Manifest.Published.Task, recipient, timeout)
	if task.gaveWay {
		// Another operation took the lock first, or a stop landed
		// before the task started. It is not a failure of the facts,
		// and the next operation runs the task again; waiting would
		// queue a timer's tick behind it, which no tick does.
		return &FactsRun{}
	}
	run := &FactsRun{Ran: task.started, Ms: task.took.Milliseconds()}
	// Nothing is recorded under a cancelled context, whichever phase it
	// was cancelled in, so the row's facts and facts_problem stay as they
	// were, and the interrupt is said once.
	interrupted := func() *FactsRun {
		run.Problem = "the facts run was interrupted"
		d.warnf("facts: %s; the previous facts stay", run.Problem)
		return run
	}
	if ctx.Err() != nil {
		return interrupted()
	}
	problem, sealed, content := task.problem, task.sealed, task.content
	var pair []byte
	var key string
	if problem == "" {
		pair, key, problem = d.signFacts(ctx, inst, sealed, content)
	}
	if ctx.Err() != nil {
		return interrupted()
	}

	now := domain.NewTime(d.now())
	stale := false
	err = d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, Options{Wait: !beforePublish}, func(ctx context.Context) error {
		fresh, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		installed, err := d.State.CurrentRelease(ctx)
		if err != nil {
			return err
		}
		if fresh.Sync.Recipient != recipient || installed.Digest != current.Digest {
			// Made for a recipient or a release that is no longer the
			// installation's: the run after that change makes new ones.
			stale = true
			return nil
		}
		facts := domain.SyncFacts{}
		if fresh.Sync.Facts != nil {
			facts = *fresh.Sync.Facts
		}
		// The same facts for the same recipient, kept whole and signed by
		// the key that signs now: the pair says them already, and a new
		// one would only move the row's digest.
		// Checked all the same, which published.refresh_every counts from.
		if kept, ok := d.keptPair(facts); problem == "" && ok && facts.Recipient == recipient &&
			kept.Content == content && kept.Key == key {
			facts.Problem, facts.Checked = "", now
			fresh.Sync.Facts = &facts
			return d.saveInstallation(ctx, fresh)
		}
		if problem == "" {
			sum := sha256.Sum256(sealed)
			digest := "sha256:" + hex.EncodeToString(sum[:])
			// Beside the facts the record names, which stay until a
			// record naming these is saved.
			if err := atomicfs.WriteFile(d.Paths.FactsFile(digest), pair, 0o600); err != nil {
				problem = "the facts could not be kept"
			} else {
				facts = domain.SyncFacts{Digest: digest, At: now, Checked: now, Recipient: recipient}
			}
		}
		if problem != "" {
			// The previous facts stay in force, and the row says why
			// they were not replaced.
			facts.Problem = problem
		}
		fresh.Sync.Facts = &facts
		if err := d.saveInstallation(ctx, fresh); err != nil {
			return err
		}
		d.removeFactsExcept(facts.Digest)
		return nil
	})
	// What the one warning says: the problem, and why it could not be
	// recorded when that failed too. The row keeps the problem alone.
	said := problem
	switch {
	case beforePublish && errors.Is(err, domain.ErrLocked):
		// Another operation took the lock while the task ran. This
		// publish goes out with the facts it has, and the next
		// successful operation, or the next publish, runs the task
		// again.
	case err != nil && ctx.Err() != nil:
		return interrupted()
	case err != nil && problem == "":
		problem = "the facts could not be recorded"
		said = problem + ": " + domain.AsError(err).Message
	case err != nil:
		said = problem + ", and that could not be recorded: " + domain.AsError(err).Message
	}
	switch {
	case stale:
		problem = "the recipient or the release changed while the task ran"
		d.warnf("facts: %s; these facts were not kept", problem)
	case problem != "" && task.hint != "":
		d.warnf("facts: %s; the previous facts stay; %s", said, task.hint)
	case problem != "":
		d.warnf("facts: %s; the previous facts stay", said)
	}
	run.OK, run.Problem = problem == "", problem
	return run
}

// makesFacts reports whether this machine makes facts: a recipient to encrypt
// them to, and a release that publishes a task.
func makesFacts(inst domain.Installation, rel domain.Release) bool {
	return inst.Sync.Recipient != "" && !rel.Manifest.Published.IsZero()
}

// removeFactsExcept removes every kept facts file but the one the record now
// names, including those a run left behind when its record did not save.
func (d *Deps) removeFactsExcept(digest string) {
	keep := d.Paths.FactsFile(digest)
	matches, _ := filepath.Glob(d.Paths.FactsFilePattern())
	for _, path := range matches {
		if path != keep {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				d.warnf("cannot remove old facts: %v", err)
			}
		}
	}
}

// signFacts signs the ciphertext with the machine key, under a comment naming
// the installation, and returns the pair as it is kept.
func (d *Deps) signFacts(ctx context.Context, inst domain.Installation, sealed []byte, content string) ([]byte, string, string) {
	key, err := d.Signer.EnsureKey(ctx)
	if err != nil {
		return nil, "", "the facts could not be signed"
	}
	sig, err := d.Signer.Sign(ctx, sealed, domain.FactsComment(inst.Product, inst.ID))
	if err != nil {
		return nil, "", "the facts could not be signed"
	}
	pair, err := json.Marshal(factsPair{Ciphertext: sealed, Signature: sig.Encoded, Content: content, Key: key.Line})
	if err != nil {
		return nil, "", "the facts could not be kept"
	}
	return pair, key.Line, ""
}

// factsTask is what running the facts task came to.
type factsTask struct {
	// problem is why there is nothing to encrypt: a class, never the
	// output, since it reaches the fleet row (decision 23's rule).
	problem string
	// hint is what the operator can do about the problem, which the row
	// never carries.
	hint string

	sealed  []byte
	content string

	// took is how long the task's operation ran; started is whether it
	// began at all.
	took    time.Duration
	started bool

	// gaveWay says another operation held the lock, or a stop landed
	// before the task started: nothing ran, and nothing is recorded.
	gaveWay bool
}

// runFactsTask runs the task and encrypts what it printed, or says why there
// is nothing to encrypt.
func (d *Deps) runFactsTask(ctx context.Context, task, recipient string, timeout time.Duration) factsTask {
	// Measured here: the record's times are whole seconds.
	began := d.now()
	result, err := RunTask(ctx, d, TaskOptions{Name: task, facts: true, timeout: timeout})
	out := factsTask{took: d.now().Sub(began), started: result.Record.ID != ""}
	run, ran := result.Data.(TaskRun)
	switch {
	case errors.Is(err, domain.ErrLocked):
		out.gaveWay = true
	case ctx.Err() != nil:
		// The caller says so, once.
	case !out.started && d.stoppedNow(ctx):
		out.gaveWay = true
	case errors.Is(err, errUnfinishedOperation):
		// The class says the machine needs a person; which operation is
		// in the record and in `morzer status`, not on a fleet screen.
		out.problem = "an unfinished operation held the facts task back"
		out.hint = "`morzer status` names the operation and what to do about it"
	case ran && run.ExitCode != nil && *run.ExitCode != 0:
		out.problem = fmt.Sprintf("the facts task exited %d", *run.ExitCode)
		out.hint = fmt.Sprintf("`morzer task run %s --output` shows what it printed", task)
	case err != nil || !ran:
		if err != nil {
			d.warnf("facts task %s: %s", task, domain.AsError(err).Message)
		}
		out.problem = "the facts task did not run"
	case run.Truncated || len(run.Stdout) > domain.FactsLimit:
		// A capture cut short can be under the bound, since the runtime
		// says only that one stream was cut: refused rather than
		// published as though it were all the task said.
		out.problem = fmt.Sprintf("the facts task printed more than %d KiB", domain.FactsLimit>>10)
	default:
		var sealed bytes.Buffer
		if err := agecrypt.Encrypt(&sealed, bytes.NewReader([]byte(run.Stdout)), []string{recipient}); err != nil {
			out.problem = "the facts could not be encrypted"
			break
		}
		sum := sha256.Sum256([]byte(run.Stdout))
		out.sealed, out.content = sealed.Bytes(), "sha256:"+hex.EncodeToString(sum[:])
	}
	return out
}

// stoppedNow reports whether the installation is stopped as it stands.
func (d *Deps) stoppedNow(ctx context.Context) bool {
	inst, err := d.loadInstallation(ctx)
	return err == nil && inst.Stopped != nil
}

// keptPair is the pair the record names, when it is here whole: its
// ciphertext is the one the record's digest names, as keptFacts requires of a
// pair a row may vouch for.
func (d *Deps) keptPair(facts domain.SyncFacts) (factsPair, bool) {
	if facts.Digest == "" {
		return factsPair{}, false
	}
	data, err := os.ReadFile(d.Paths.FactsFile(facts.Digest))
	if err != nil {
		return factsPair{}, false
	}
	var pair factsPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return factsPair{}, false
	}
	sum := sha256.Sum256(pair.Ciphertext)
	return pair, "sha256:"+hex.EncodeToString(sum[:]) == facts.Digest
}

// keptFacts is the facts pair kept for the next row publish, when there is
// one this machine still vouches for: made for the recipient configured now,
// and the pair the record names.
func (d *Deps) keptFacts(inst domain.Installation) (sealed, sig []byte, ok bool) {
	f := inst.Sync.Facts
	if f == nil || f.Digest == "" || inst.Sync.Recipient == "" || f.Recipient != inst.Sync.Recipient {
		return nil, nil, false
	}
	data, err := os.ReadFile(d.Paths.FactsFile(f.Digest))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			d.warnf("cannot read this machine's facts: %v", err)
		}
		return nil, nil, false
	}
	var pair factsPair
	if err := json.Unmarshal(data, &pair); err != nil {
		return nil, nil, false
	}
	sum := sha256.Sum256(pair.Ciphertext)
	if "sha256:"+hex.EncodeToString(sum[:]) != f.Digest {
		// Not the facts the record names, so not ones a row can vouch
		// for: the next run replaces them.
		return nil, nil, false
	}
	return pair.Ciphertext, pair.Signature, true
}
