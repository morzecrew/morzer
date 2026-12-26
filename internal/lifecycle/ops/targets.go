package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
)

// resolveTargets turns the installation's configured targets into references an
// adapter can use, credentials attached.
//
// This is the only place a target's credentials are read. An adapter must not
// know that a secret store exists -- and more importantly, this is the one layer
// that can also take them from a flag or from the environment, which is what a
// recovery needs when the secret store is on the machine that died.
func (d *Deps) resolveTargets(ctx context.Context, inst domain.Installation) ([]ports.TargetRef, error) {
	if !inst.Backup.HasTargets() {
		return nil, nil
	}
	if d.Targets == nil {
		return nil, domain.Internal(nil,
			"this installation configures backup targets but no target registry was wired")
	}

	out := make([]ports.TargetRef, 0, len(inst.Backup.Targets))
	for _, cfg := range inst.Backup.Targets {
		ref, err := d.resolveTarget(ctx, cfg)
		if err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, nil
}

// resolveTarget resolves one configured target.
func (d *Deps) resolveTarget(ctx context.Context, cfg domain.BackupTargetConfig) (ports.TargetRef, error) {
	return d.resolveTargetWith(ctx, cfg, ports.TargetURL)
}

// objectSchemes are the transports sync and the fleet reach: the backup
// targets', and a git repository's where the build wires one.
func (d *Deps) objectSchemes() []string {
	if s, ok := d.Objects.(interface{ Schemes() []string }); ok {
		return s.Schemes()
	}
	if d.Targets != nil {
		return d.Targets.Schemes()
	}
	return nil
}

// syncTargetConfig is sync.target as a target to resolve.
func syncTargetConfig(cfg domain.SyncConfig) domain.BackupTargetConfig {
	return domain.BackupTargetConfig{
		URL: cfg.Target, Credentials: cfg.Credentials, Proxies: cfg.Proxy, ProxyCredentials: cfg.ProxyCredentials,
	}
}

// resolveSyncTarget resolves sync.target, which may be a git repository
// (RFC 0069 decision 1).
func (d *Deps) resolveSyncTarget(ctx context.Context, cfg domain.BackupTargetConfig) (ports.TargetRef, error) {
	return d.resolveTargetWith(ctx, cfg, ports.SyncTargetURL)
}

func (d *Deps) resolveTargetWith(
	ctx context.Context, cfg domain.BackupTargetConfig, parse func(string) (ports.TargetRef, error),
) (ports.TargetRef, error) {
	ref, err := parse(cfg.URL)
	if err != nil {
		return ports.TargetRef{}, err
	}
	if cfg.Credentials != "" {
		creds, err := d.targetCredentials(ctx, cfg.Credentials)
		if err != nil {
			return ports.TargetRef{}, err
		}
		ref = ref.WithCredentials(creds)
	}
	ref.Proxies, err = d.proxyRoutes(ctx, ref, cfg.Proxies, cfg.ProxyCredentials, ports.TargetCredentials{})
	return ref, err
}

// proxyRoutes resolves a target's proxies and their logins (RFC 0066). A
// login comes from the secret named at the proxy's position, or, for a target
// named with --credentials-file, from that document, which a machine with no
// secret store can still hand in (decision 11).
func (d *Deps) proxyRoutes(
	ctx context.Context, ref ports.TargetRef, proxies, logins []string, file ports.TargetCredentials,
) ([]ports.ProxyRoute, error) {
	if len(proxies) == 0 {
		if len(logins) > 0 {
			return nil, domain.Usage("--proxy-credentials names logins for no proxy").
				WithHint("give one --proxy-credentials per --proxy, in the same order")
		}
		return nil, nil
	}
	if ref.Scheme != "s3" && ref.Scheme != "git+https" {
		return nil, domain.Usage("%s is reached directly: a proxy is only for s3:// and git+https:// targets", ref).
			WithHint("an ssh:// or git+ssh:// target cannot go through a proxy yet, and a file:// one is local")
	}
	if len(logins) > len(proxies) {
		return nil, domain.Usage("%d proxy logins for %d proxies", len(logins), len(proxies)).
			WithHint("give one --proxy-credentials per --proxy, in the same order")
	}
	routes := make([]ports.ProxyRoute, len(proxies))
	// Read once for every login: each read decrypts the whole store.
	var set *domain.SecretSet
	for n, raw := range proxies {
		u, err := domain.ParseProxy(raw)
		if err != nil {
			return nil, err
		}
		routes[n] = ports.ProxyRoute{URL: u.String(), Username: file.ProxyUsername, Password: file.ProxyPassword}
		if n >= len(logins) || logins[n] == "" {
			continue
		}
		if set == nil {
			if d.Secrets == nil {
				return nil, domain.Internal(nil, "a proxy names a login but no secret store was wired")
			}
			loaded, err := d.Secrets.Load(ctx)
			if err != nil {
				return nil, domain.BackupError(err, "cannot read a proxy's login")
			}
			set = &loaded
		}
		user, pass, err := d.proxyLogin(*set, logins[n])
		if err != nil {
			return nil, err
		}
		routes[n].Username, routes[n].Password = user, pass
	}
	return routes, nil
}

// proxyLogin reads a proxy's `user:password` out of the secret set.
func (d *Deps) proxyLogin(set domain.SecretSet, name string) (string, string, error) {
	secret, ok := set.Get(name)
	if !ok {
		return "", "", domain.BackupError(domain.ErrNotFound,
			"a proxy names the login %q, which is not set", name).
			WithHint("set it with `morzer secret set %s`; the value is user:password", name)
	}
	user, pass, found := strings.Cut(secret.Reveal(), ":")
	if !found || user == "" {
		// The value is not quoted: it is a password.
		return "", "", domain.BackupError(nil, "the secret %q is not a proxy login", name).
			WithHint("its value is user:password")
	}
	if d.Redactor != nil {
		d.Redactor.Register(pass)
	}
	return user, pass, nil
}

// targetCredentials reads a credential document out of the secret store.
//
// One secret holds one document rather than one field, because a target needs
// several values at once -- an access key and its secret, or a private key and
// the host key that pins the server -- and three secrets that must be rotated
// together is three chances to rotate two of them.
func (d *Deps) targetCredentials(ctx context.Context, name string) (ports.TargetCredentials, error) {
	if d.Secrets == nil {
		return ports.TargetCredentials{}, domain.Internal(nil,
			"a backup target names credentials but no secret store was wired")
	}

	set, err := d.Secrets.Load(ctx)
	if err != nil {
		return ports.TargetCredentials{}, domain.BackupError(err,
			"cannot read the credentials for a backup target")
	}
	secret, ok := set.Get(name)
	if !ok {
		return ports.TargetCredentials{}, domain.BackupError(domain.ErrNotFound,
			"the backup target names credentials %q, which is not set", name).
			WithHint("set them with `morzer secret set %s`; the value is a small "+
				"YAML document -- see `morzer backup target add --help`", name)
	}

	creds, err := ParseTargetCredentials(secret.Reveal())
	if err != nil {
		// The cause is never wrapped with the value: a parse error from a
		// YAML decoder can quote the line it failed on, and that line is
		// the credential.
		return ports.TargetCredentials{}, domain.BackupError(nil,
			"the secret %q is not a backup credential document: %s",
			name, domain.AsError(err).Message).
			WithHint("%s", domain.AsError(err).Hint)
	}

	// Everything sensitive in it is registered for redaction before it can
	// reach a log line or a subprocess argument.
	if d.Redactor != nil {
		d.Redactor.Register(creds.Redactions()...)
	}
	return creds, nil
}

// ParseTargetCredentials reads the credential document a target secret holds.
//
// Exported because the CLI parses one too, when an operator supplies it from a
// file during a recovery on a machine whose secret store is not there yet.
func ParseTargetCredentials(raw string) (ports.TargetCredentials, error) {
	var creds ports.TargetCredentials
	if strings.TrimSpace(raw) == "" {
		return creds, domain.ValidationError(nil, "it is empty").
			WithHint("a credential document is YAML: access_key_id and " +
				"secret_access_key for s3://, private_key and known_hosts for ssh:// and git+ssh://, " +
				"token and username for git+https://")
	}

	if err := yaml.Unmarshal([]byte(raw), &creds); err != nil {
		// Deliberately not %v on the decoder's error: it quotes the
		// offending line, which here is a credential.
		return ports.TargetCredentials{}, domain.ValidationError(nil, "it is not valid YAML").
			WithHint("a credential document is YAML: access_key_id and " +
				"secret_access_key for s3://, private_key and known_hosts for ssh:// and git+ssh://, " +
				"token and username for git+https://")
	}
	if creds.IsZero() {
		return creds, domain.ValidationError(nil, "it names no credential field").
			WithHint("expected some of: access_key_id, secret_access_key, region, " +
				"endpoint, private_key, passphrase, known_hosts, username, token")
	}
	return creds, nil
}

// targetSummary renders a target list for a log line or a step detail.
func targetSummary(refs []ports.TargetRef) string {
	out := make([]string, len(refs))
	for i, r := range refs {
		out[i] = r.String()
	}
	return strings.Join(out, ", ")
}

// remoteRetention applies the retention policy to a target.
//
// The same policy as the local pass and the same refusal: never the most
// recent, never the newest pre-update backups. Two passes over one policy is one
// policy too few to contradict itself; they run at different times against
// different listings, so the worst they can disagree about is an extra copy
// retained.
//
// Only this installation's own backups are counted or removed. One target can
// hold several installations' backups (#436), and the local pass only ever sees
// its own; counting the others let each installation's retention delete the
// rest past its own keep count. A manifest naming no installation is not
// counted either, because nothing says it is this installation's to delete.
//
// Both layouts are counted together (RFC 0062 decision 2), so the backups an
// older manager left at the root age out under the same keep count, and a
// backup in both is one backup whose every copy goes (decision 11).
func (d *Deps) remoteRetention(
	ctx context.Context, inst domain.Installation, ref ports.TargetRef, policy ports.RetentionPolicy,
) ([]string, error) {
	backups, err := d.readBackups(ctx, ref, ownerOf(inst), prefixOnly(inst.Backup.Targets, ref, false))
	if err != nil {
		return nil, err
	}

	// Newest first, which is the order Prunes reads.
	reasons := make([]string, len(backups))
	for i, b := range backups {
		reasons[i] = b.Manifest.Reason
	}

	var removed []string
	for i, prune := range policy.Prunes(reasons) {
		if !prune {
			continue
		}
		b := backups[i]
		for _, copyRef := range b.Copies {
			if err := d.Targets.Remove(ctx, copyRef); err != nil {
				return removed, err
			}
		}
		removed = append(removed, b.Manifest.ID)
	}
	return removed, nil
}

// TargetStatus is what `doctor` and `backup target list` report about one
// configured target.
type TargetStatus struct {
	URL string `json:"url"`

	// Reachable is whether the target answered a listing.
	Reachable bool `json:"reachable"`

	// Error is why it did not, when it did not.
	Error string `json:"error,omitempty"`

	// Hint is the remedy the failure carried, when it carried one: a root
	// the credential cannot list names --prefix-only.
	Hint string `json:"hint,omitempty"`

	// Backups is how many are there.
	Backups int `json:"backups"`

	// Latest is the newest backup on the target.
	Latest string `json:"latest,omitempty"`

	// PrefixOnly is whether the target is read only under the
	// installation's prefix (RFC 0062 decision 3).
	PrefixOnly bool `json:"prefix_only,omitempty"`

	// Proxies are what the target is reached through, in order (RFC 0066).
	Proxies []string `json:"proxies,omitempty"`
}

// TargetStatuses probes every configured target.
//
// Read-only and best effort: a target that cannot be reached is a finding to
// report, never a reason to fail the command that asked.
func (d *Deps) TargetStatuses(ctx context.Context, inst domain.Installation) []TargetStatus {
	out := make([]TargetStatus, 0, len(inst.Backup.Targets))

	for _, cfg := range inst.Backup.Targets {
		status := TargetStatus{URL: cfg.URL, PrefixOnly: cfg.PrefixOnly, Proxies: cfg.Proxies}

		ref, err := d.resolveTarget(ctx, cfg)
		if err != nil {
			status.Error, status.Hint = domain.AsError(err).Message, domain.AsError(err).Hint
			out = append(out, status)
			continue
		}

		// This installation's backups only, in both layouts (RFC 0062
		// decision 4): another machine's newest is not this one's latest.
		backups, err := d.readBackups(ctx, ref, ownerOf(inst), cfg.PrefixOnly)
		if err != nil {
			status.Error, status.Hint = domain.AsError(err).Message, domain.AsError(err).Hint
			out = append(out, status)
			continue
		}

		status.Reachable = true
		status.Backups = len(backups)
		if len(backups) > 0 {
			status.Latest = backups[0].Manifest.ID
		}
		out = append(out, status)
	}
	return out
}

// TargetAddOptions configures adding a target.
type TargetAddOptions struct {
	Options

	URL string

	// Credentials names a secret holding the target's credential document.
	Credentials string

	// PrefixOnly records that the target is never read at its root (RFC
	// 0062 decision 3).
	PrefixOnly bool

	// Proxies and ProxyCredentials are recorded with the target, in order
	// (RFC 0066 decisions 1 and 16).
	Proxies          []string
	ProxyCredentials []string
}

// TargetAdd records a new place this deployment's backups are kept.
//
// The target is reached before it is recorded. A target that only fails at push
// time fails during the nightly backup -- and because a failed push fails the
// backup, a typo here would turn into a red operation at three in the morning
// rather than an error at the terminal where it was made.
func TargetAdd(ctx context.Context, d *Deps, opts TargetAddOptions) (Result, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	if d.Targets == nil {
		return Result{}, domain.Internal(nil, "no backup target registry was wired")
	}

	ref, err := ports.TargetURL(opts.URL)
	if err != nil {
		return Result{}, err
	}
	if targetIndex(inst, ref) >= 0 {
		return Result{}, domain.Usage("%s is already a backup target", ref).
			WithHint("run `morzer backup target list` to see them all")
	}

	cfg := domain.BackupTargetConfig{
		URL: ref.String(), Credentials: opts.Credentials, PrefixOnly: opts.PrefixOnly,
		Proxies: opts.Proxies, ProxyCredentials: opts.ProxyCredentials,
	}
	resolved, err := d.resolveTarget(ctx, cfg)
	if err != nil {
		return Result{}, err
	}
	const unchanged = "it was not added"

	// The reachability check runs either way -- it reads and mutates nothing
	// -- so a dry run still tells an operator whether the target they are
	// about to add actually answers, which is the only question worth asking
	// before adding one. Without the lock here; the real add probes again
	// inside it.
	if opts.DryRun {
		if err := d.probeTarget(ctx, opts.Timeout, inst, resolved, cfg, unchanged); err != nil {
			return Result{}, err
		}
		return Result{
			Summary: fmt.Sprintf("would add backup target %s, which answers", ref),
			Data:    cfg,
		}, nil
	}

	// Read again *inside* the lock, and appended to that copy. The
	// installation above was loaded before the lock was held, so writing it
	// back would overwrite whatever a concurrent `config set` recorded in
	// between -- taking the lock and then saving stale data is the same lost
	// update, arriving more slowly.
	if err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts.Options,
		func(ctx context.Context) error {
			current, err := d.loadInstallation(ctx)
			if err != nil {
				return err
			}
			// Checked again against that fresh copy. The check at the
			// top ran against an installation loaded before the lock,
			// so a second `target add` for the same URL passed it and
			// appended anyway.
			//
			// The duplicate does not reach the file -- validation
			// refuses to save an installation that lists one target
			// twice -- so this is about which refusal an operator
			// reads. Without it they get "manifest is invalid:
			// backup.targets[2].url: is listed twice", which describes
			// a corrupt configuration and names an array index, for
			// what is simply a target they already have.
			if targetIndex(current, ref) >= 0 {
				return domain.Usage("%s is already a backup target", ref).
					WithHint("run `morzer backup target list` to see them all")
			}
			// Probed against the installation read here, the one the
			// target is added to: the prefix probed is the one it
			// will be read under, which with --prefix-only is the
			// whole probe.
			if err := d.probeTarget(ctx, opts.Timeout, current, resolved, cfg, unchanged); err != nil {
				return err
			}
			current.Backup.Targets = append(current.Backup.Targets, cfg)
			if err := d.saveInstallation(ctx, current); err != nil {
				return err
			}
			// The first target is what a fleet timer needs to exist
			// (RFC 0026 P4), so the unit set is reconciled here as
			// well as after a `config set`. An operator who adds a
			// target a month after `init` must get the timer, for
			// the same reason one who configures a channel does --
			// and after the state rather than before, so a crash
			// between the two leaves a timer the next change
			// reconciles rather than a schedule with nowhere to
			// publish.
			//
			// **A reconciliation that fails does not fail the add**,
			// which is the opposite of what `config set` does and for
			// a reason that only applies here. The target is on disk
			// and every later command will see it, so an error would
			// describe an outcome that did not happen -- and the
			// repair it invites does not exist: re-running `target
			// add` meets "already a backup target" and refuses before
			// reaching this line, so the machine would be stuck
			// exactly as it is with no command to type. `config set`
			// has no such trap, because a setting can be set again.
			if err := d.refreshUnits(ctx, current); err != nil {
				d.warnf("the target was added and its publish timer was not "+
					"installed: %s; `morzer doctor` reports it until "+
					"something reconciles the units",
					domain.AsError(err).Message)
			}
			return nil
		}); err != nil {
		return Result{}, err
	}

	return Result{
		Summary: fmt.Sprintf("backup target %s added; the next backup will be copied there", ref),
		Data:    cfg,
	}, nil
}

// targetProbeTimeout bounds the probe in `backup target add` when --timeout
// does not, as `doctor` bounds its own per target.
const targetProbeTimeout = 30 * time.Second

// probeTarget reads a target the way it will be read: this installation's
// prefix, and the root unless it is prefix-only (RFC 0062 §5.3).
//
// Bounded, by --timeout or targetProbeTimeout, because the real add runs it
// holding the deployment lock: a target that accepted a connection and then
// stopped answering would otherwise block every backup for as long as it
// stayed silent. unchanged opens the hint, saying what a refusal left as it was.
func (d *Deps) probeTarget(
	ctx context.Context, bound time.Duration,
	inst domain.Installation, resolved ports.TargetRef, cfg domain.BackupTargetConfig, unchanged string,
) error {
	if bound <= 0 {
		bound = targetProbeTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	if _, err := d.readBackups(ctx, resolved, ownerOf(inst), cfg.PrefixOnly); err != nil {
		// The reason a read gives, when it gives one: a root the
		// credential cannot list names --prefix-only.
		hint := "a target that cannot be reached fails every backup at the push step"
		if inner := domain.AsError(err).Hint; inner != "" {
			hint = inner
		}
		return domain.BackupError(err, "the backup target %s does not answer", resolved).
			WithHint("%s; %s", unchanged, hint)
	}
	return nil
}

// targetIndex is where this installation keeps backups at ref among its
// targets, or -1 when it does not.
//
// By canonical form, not by the string an operator typed: `file:///mnt/a`,
// `file://localhost/mnt/a` and `file:///mnt/a/` are one directory, and letting
// all three in meant pushing to it three times.
func targetIndex(inst domain.Installation, ref ports.TargetRef) int {
	for n, existing := range inst.Backup.Targets {
		if parsed, err := ports.TargetURL(existing.URL); err == nil &&
			parsed.Canonical() == ref.Canonical() {
			return n
		}
	}
	return -1
}

// notATarget refuses a URL this installation keeps no backups at.
func notATarget(ref ports.TargetRef) error {
	return domain.Usage("%s is not a backup target of this installation", ref).
		WithHint("run `morzer backup target list` to see them")
}

// TargetRemove stops keeping backups at a target.
//
// Nothing on the target is deleted. An operator retiring one medium for another
// wants the old copies to stay exactly where they are, and a command that
// silently erased an off-site archive because its URL was removed from a config
// file would be the worst possible reading of "remove".
func TargetRemove(ctx context.Context, d *Deps, opts Options, url string) (Result, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}

	ref, err := ports.TargetURL(url)
	if err != nil {
		return Result{}, err
	}

	kept := make([]domain.BackupTargetConfig, 0, len(inst.Backup.Targets))
	var found bool
	for _, cfg := range inst.Backup.Targets {
		if parsed, perr := ports.TargetURL(cfg.URL); perr == nil && parsed.Canonical() == ref.Canonical() {
			found = true
			continue
		}
		kept = append(kept, cfg)
	}
	if !found {
		return Result{}, notATarget(ref)
	}

	summary := fmt.Sprintf("backup target %s removed; what is already there was left alone", ref)
	if len(kept) == 0 {
		summary += "\nevery copy of this deployment's data is now on this machine"
	}

	if opts.DryRun {
		return Result{Summary: "would remove backup target " + ref.String()}, nil
	}

	// Recomputed inside the lock against a fresh read, for the same reason
	// TargetAdd does: `kept` was derived from a copy loaded before the lock,
	// and writing it back would discard anything recorded in between.
	if err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts,
		func(ctx context.Context) error {
			current, err := d.loadInstallation(ctx)
			if err != nil {
				return err
			}
			remaining := make([]domain.BackupTargetConfig, 0, len(current.Backup.Targets))
			for _, cfg := range current.Backup.Targets {
				if parsed, perr := ports.TargetURL(cfg.URL); perr == nil &&
					parsed.Canonical() == ref.Canonical() {
					continue
				}
				remaining = append(remaining, cfg)
			}
			current.Backup.Targets = remaining
			if err := d.saveInstallation(ctx, current); err != nil {
				return err
			}
			// And the last one going takes the timer with it. A
			// machine still publishing on a schedule to a target
			// its operator removed would fail every hour on a
			// refusal they already made.
			//
			// A warning for the same reason as the add: the target is
			// gone from the configuration whatever systemd said, and
			// re-running meets "is not a backup target".
			if err := d.refreshUnits(ctx, current); err != nil {
				d.warnf("the target was removed and its publish timer was not "+
					"taken away: %s; `morzer doctor` reports it until "+
					"something reconciles the units",
					domain.AsError(err).Message)
			}
			return nil
		}); err != nil {
		return Result{}, err
	}

	return Result{Summary: summary}, nil
}

// TargetSetOptions configures changing how a target is reached.
type TargetSetOptions struct {
	Options

	URL string

	// Proxies and ProxyCredentials replace the target's own, in order (RFC
	// 0066 decisions 13 and 16). NoProxy clears both instead, so the target
	// is reached as one added without a proxy.
	Proxies          []string
	ProxyCredentials []string
	NoProxy          bool
}

// TargetSet changes the proxies a target is reached through and keeps
// everything else it was added with.
//
// Remove-then-add was the only way before, and each half was a hazard: a new
// proxy that failed add's check left no target at all, and removing the last
// target took the publish timer with it until the add brought it back. Here
// the target is reached through the new route first and the old route
// replaced in the same save, so a refusal leaves it exactly as it was.
//
// Units are not reconciled. The unit set reads whether there is a target
// (FleetTimerExists), never how one is reached, and this never adds or
// removes one.
func TargetSet(ctx context.Context, d *Deps, opts TargetSetOptions) (Result, error) {
	switch {
	case opts.NoProxy && (len(opts.Proxies) > 0 || len(opts.ProxyCredentials) > 0):
		return Result{}, domain.Usage("--no-proxy is refused beside --proxy and --proxy-credentials").
			WithHint("give --no-proxy alone to drop the target's proxies, or --proxy once per proxy")
	case !opts.NoProxy && len(opts.Proxies) == 0 && len(opts.ProxyCredentials) == 0:
		return Result{}, domain.Usage("nothing to change").
			WithHint("name the new proxies with --proxy, or drop them with --no-proxy")
	}

	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	if d.Targets == nil {
		return Result{}, domain.Internal(nil, "no backup target registry was wired")
	}
	ref, err := ports.TargetURL(opts.URL)
	if err != nil {
		return Result{}, err
	}
	// Resolved before the lock, so a scheme, proxy or login add would
	// refuse is refused here before anything waits on the lock.
	_, cfg, resolved, err := d.rerouted(ctx, inst, ref, opts)
	if err != nil {
		return Result{}, err
	}
	const unchanged = "it was not changed, and its old proxy settings are still in force"

	if opts.DryRun {
		if err := d.probeTarget(ctx, opts.Timeout, inst, resolved, cfg, unchanged); err != nil {
			return Result{}, err
		}
		return Result{
			Summary: fmt.Sprintf("backup target %s would be reached %s, and answers that way", ref, route(cfg)),
			Data:    cfg,
		}, nil
	}

	// Found and rebuilt again from a fresh read inside the lock, as TargetAdd
	// does: the target may have been removed since the read above, and
	// writing back that copy would undo whatever was recorded in between.
	if err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts.Options,
		func(ctx context.Context) error {
			current, err := d.loadInstallation(ctx)
			if err != nil {
				return err
			}
			var n int
			if n, cfg, resolved, err = d.rerouted(ctx, current, ref, opts); err != nil {
				return err
			}
			if err := d.probeTarget(ctx, opts.Timeout, current, resolved, cfg, unchanged); err != nil {
				return err
			}
			current.Backup.Targets[n] = cfg
			return d.saveInstallation(ctx, current)
		}); err != nil {
		return Result{}, err
	}

	return Result{
		Summary: fmt.Sprintf("backup target %s is now reached %s", ref, route(cfg)),
		Data:    cfg,
	}, nil
}

// rerouted is the target at ref in inst with opts' proxies in place of its
// own, resolved as add resolves one, and its position.
func (d *Deps) rerouted(
	ctx context.Context, inst domain.Installation, ref ports.TargetRef, opts TargetSetOptions,
) (int, domain.BackupTargetConfig, ports.TargetRef, error) {
	n := targetIndex(inst, ref)
	if n < 0 {
		return 0, domain.BackupTargetConfig{}, ports.TargetRef{}, notATarget(ref)
	}
	cfg := inst.Backup.Targets[n]
	cfg.Proxies, cfg.ProxyCredentials = opts.Proxies, opts.ProxyCredentials
	resolved, err := d.resolveTarget(ctx, cfg)
	return n, cfg, resolved, err
}

// route says how a target is reached, for a summary. Not "directly" without
// proxies: a target with none of its own follows HTTPS_PROXY where it is set
// (RFC 0072 decision 11).
func route(cfg domain.BackupTargetConfig) string {
	if len(cfg.Proxies) == 0 {
		return "without a proxy of its own"
	}
	return "through " + strings.Join(cfg.Proxies, ", then ")
}

// TargetList reports every configured target and whether it answers.
func TargetList(ctx context.Context, d *Deps) ([]TargetStatus, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return nil, err
	}
	if d.Targets == nil {
		return nil, domain.Internal(nil, "no backup target registry was wired")
	}
	return d.TargetStatuses(ctx, inst), nil
}

// TargetOptions selects which target a read-only command addresses.
type TargetOptions struct {
	Options

	// URL names one target. Empty means every target the installation
	// configures.
	URL string

	// Sync lets URL name a git repository: the command reads or writes sync
	// documents or fleet rows, never backups (RFC 0069 decision 1).
	Sync bool

	// Credentials are supplied from outside the secret store.
	//
	// This is the escape hatch of RFC 0009 §5.5, and it is not a
	// convenience. On a rebuilt machine the credentials for the bucket are
	// in the secret state, the secret state is in the backup, and the
	// backup is in the bucket. An operator who has the bucket and an access
	// key must be able to break that circle from outside, or the recovery
	// path only works on machines that did not need it.
	Credentials ports.TargetCredentials

	// Installation and Product name whose backups to read on a machine with
	// no installation (RFC 0062 decision 13). On a machine with one,
	// Installation may only name it. Product is set only when the operator
	// chose one: the paths fall back to a placeholder when nobody did.
	Installation string
	Product      string

	// PrefixOnly reads a target named with URL only under the prefix, as
	// a configured target's own setting does (RFC 0062 decision 15).
	PrefixOnly bool

	// Proxies and ProxyCredentials reach a target named with URL through
	// proxies, as a configured target's own do (RFC 0066 decision 6).
	Proxies          []string
	ProxyCredentials []string

	// ProxyLogins are the logins read from files, one per Proxies or none,
	// for a machine with no secret state to name them in (#492). Each
	// replaces the credentials file's login at its position; the zero value
	// is no login.
	ProxyLogins []ProxyLogin
}

// ProxyLogin is a proxy's user and password; the zero value is none.
type ProxyLogin struct{ Username, Password string }

// checkProxyLogins refuses login files that do not pair with the proxies:
// one per proxy or none, and never beside a login named as a secret.
func checkProxyLogins(opts TargetOptions) error {
	if len(opts.ProxyLogins) == 0 {
		return nil
	}
	if len(opts.ProxyCredentials) > 0 {
		return domain.Usage("--proxy-credentials-file and --proxy-credentials both name proxy logins").
			WithHint("name each proxy's login one way: a file, or a secret")
	}
	if len(opts.ProxyLogins) != len(opts.Proxies) {
		return domain.Usage("%d proxy login files for %d proxies", len(opts.ProxyLogins), len(opts.Proxies)).
			WithHint("give one --proxy-credentials-file per --proxy, in the same order, an empty file for none")
	}
	return nil
}

// installationAbsent reports that this machine has no installation to read,
// rather than one it could not.
func (d *Deps) installationAbsent(ctx context.Context) bool {
	if d.noSelection() != nil {
		return false
	}
	exists, err := d.State.InstallationExists(ctx)
	return err == nil && !exists
}

// RemoteBackup is one backup on one target.
type RemoteBackup struct {
	Target   string               `json:"target"`
	Manifest ports.BackupManifest `json:"manifest"`
}

// targetsFor resolves the targets a read-only command should address.
//
// A URL given on the command line that matches a configured target picks up
// that target's stored credentials, so `--target` is a filter in the ordinary
// case and a complete specification in the recovery case. Explicitly supplied
// credentials always win: during a recovery the stored ones may be wrong, or
// unreadable, or the reason the operator is here.
func (d *Deps) targetsFor(ctx context.Context, opts TargetOptions) ([]ports.TargetRef, error) {
	if err := checkProxyLogins(opts); err != nil {
		return nil, err
	}
	refs, err := d.resolveTargetsFor(ctx, opts)
	if err != nil || len(opts.ProxyLogins) == 0 {
		return refs, err
	}
	// The routes were built from opts.Proxies in order, so each position is
	// the login file's.
	for i := range refs {
		for n := range refs[i].Proxies {
			login := opts.ProxyLogins[n]
			refs[i].Proxies[n].Username, refs[i].Proxies[n].Password = login.Username, login.Password
			if d.Redactor != nil && login.Password != "" {
				d.Redactor.Register(login.Password)
			}
		}
	}
	return refs, nil
}

// resolveTargetsFor is targetsFor before the login files are applied.
func (d *Deps) resolveTargetsFor(ctx context.Context, opts TargetOptions) ([]ports.TargetRef, error) {
	if d.Targets == nil {
		return nil, domain.Internal(nil, "no backup target registry was wired")
	}
	// A configured target carries its own setting, so the flag has nothing
	// to apply to without one named (.telltale/specs/0062-backups-of-each-installation-under-a-prefix-of-its-own/phases/p2.yaml).
	// Credentials from a file apply to the target named; without one, every
	// configured target is read with its own stored credentials, and a file
	// that went unused would leave an operator believing it was.
	if !opts.Credentials.IsZero() && opts.URL == "" {
		return nil, domain.Usage("--credentials-file needs --target").
			WithHint("name the target the credentials are for, e.g. " +
				"--target s3://backups.example/demo")
	}
	if opts.PrefixOnly && opts.URL == "" {
		return nil, domain.Usage("--prefix-only needs --target").
			WithHint("a configured target is read as `backup target add --prefix-only` " +
				"recorded it; name another with --target to read it only under the prefix")
	}
	if (len(opts.Proxies) > 0 || len(opts.ProxyCredentials) > 0) && opts.URL == "" {
		return nil, domain.Usage("--proxy needs --target").
			WithHint("a configured target goes through the proxies `backup target add` " +
				"recorded; name another with --target to reach it through a proxy")
	}

	if opts.URL != "" {
		parse := ports.TargetURL
		if opts.Sync {
			parse = ports.SyncTargetURL
		}
		ref, err := parse(opts.URL)
		if err != nil {
			return nil, err
		}
		// The configured target this URL names, if any. Not fatal when the
		// installation is unreadable: that is the state a recovery starts
		// in, and a file:// target needs no credential at all.
		var cfg *domain.BackupTargetConfig
		inst, loadErr := d.loadInstallation(ctx)
		if loadErr == nil {
			for _, c := range inst.Backup.Targets {
				if parsed, parseErr := ports.TargetURL(c.URL); parseErr == nil && parsed.Canonical() == ref.Canonical() {
					cfg = &c
					break
				}
			}
			// sync.target is a configured target too, for a command that
			// reaches it: named, it keeps its credential and its route
			// (RFC 0069).
			if cfg == nil && opts.Sync && inst.Sync.Target != "" {
				if parsed, parseErr := ports.SyncTargetURL(inst.Sync.Target); parseErr == nil && parsed.Canonical() == ref.Canonical() {
					sync := syncTargetConfig(inst.Sync)
					cfg = &sync
				}
			}
		}
		// Proxies named with the target replace a configured target's own;
		// without them, a configured target keeps its route whatever
		// supplies its credentials (RFC 0066 decision 8).
		flagged := len(opts.Proxies) > 0 || len(opts.ProxyCredentials) > 0
		// An installation that is there and cannot be read may name proxies
		// for this target, so it is not read without a route named here
		// (RFC 0066 decision 24). One that is not there names none.
		if loadErr != nil && !flagged && (ref.Scheme == "s3" || ref.Scheme == "git+https") && !d.installationAbsent(ctx) {
			return nil, domain.InstallationError(loadErr,
				"%s is not read: the installation that may name its proxies cannot be read", ref).
				WithHint("repair the installation, or name the target's proxies with --proxy")
		}
		named := func(ref ports.TargetRef) ([]ports.TargetRef, error) {
			if !flagged {
				return []ports.TargetRef{ref}, nil
			}
			routes, err := d.proxyRoutes(ctx, ref, opts.Proxies, opts.ProxyCredentials, opts.Credentials)
			if err != nil {
				return nil, err
			}
			ref.Proxies = routes
			return []ports.TargetRef{ref}, nil
		}
		if !opts.Credentials.IsZero() {
			// Registered here as well as in targetCredentials. The
			// secret-store path arms the redactor; credentials handed in
			// from a file did not, so the second line of defence was
			// missing on exactly the path a recovery uses.
			if d.Redactor != nil {
				d.Redactor.Register(opts.Credentials.Redactions()...)
			}
			ref = ref.WithCredentials(opts.Credentials)
			if flagged || cfg == nil {
				return named(ref)
			}
			// A proxy login in the file replaces the configured ones, as
			// its credentials replace the stored ones.
			logins := cfg.ProxyCredentials
			if opts.Credentials.ProxyUsername != "" || opts.Credentials.ProxyPassword != "" {
				logins = nil
			}
			routes, err := d.proxyRoutes(ctx, ref, cfg.Proxies, logins, opts.Credentials)
			if err != nil {
				return nil, err
			}
			ref.Proxies = routes
			return []ports.TargetRef{ref}, nil
		}
		if cfg != nil {
			// The route named here replaces the configured one before it is
			// resolved, so the stored credentials still apply and the
			// replaced proxies' logins are never read.
			use := *cfg
			if flagged {
				use.Proxies, use.ProxyCredentials = opts.Proxies, opts.ProxyCredentials
			}
			resolved, err := d.resolveTargetWith(ctx, use, parse)
			switch {
			case err == nil:
				return []ports.TargetRef{resolved}, nil
			case len(cfg.Proxies) > 0 && !flagged:
				// Read as the bare URL, it would go direct.
				return nil, err
			}
		}
		return named(ref)
	}

	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return nil, err
	}
	// Rows and documents go to a git sync.target in place of the backup
	// targets, so a command reading them reads it (RFC 0069 decision 8).
	if opts.Sync && inst.Sync.Git() {
		target, err := d.resolveSyncTarget(ctx, syncTargetConfig(inst.Sync))
		if err != nil {
			return nil, err
		}
		return []ports.TargetRef{target}, nil
	}
	if !inst.Backup.HasTargets() {
		return nil, domain.Usage("this installation configures no backup targets").
			WithHint("name one with --target, or add one with " +
				"`morzer backup target add file:///mnt/backups`")
	}
	return d.resolveTargets(ctx, inst)
}

// ListRemote enumerates the backups on a target, newest first.
//
// Only manifests are transferred, and the manifest is the one plaintext file in
// a backup -- so this works from a machine that has lost every key it ever had,
// which is the machine most likely to be running it.
//
// On a machine with an installation, only its backups, in both layouts (RFC
// 0062 decision 4). On one with none, every installation's the flags do not
// narrow away, each named by its manifest (decision 12).
func ListRemote(ctx context.Context, d *Deps, opts TargetOptions) ([]RemoteBackup, error) {
	targets, err := d.targetsFor(ctx, opts)
	if err != nil {
		return nil, err
	}
	owner, err := d.readerOwner(ctx, opts)
	if err != nil {
		return nil, err
	}
	only := d.prefixOnlyFor(ctx, opts)

	var out []RemoteBackup
	for _, target := range targets {
		backups, err := d.readBackups(ctx, target, owner, only(target))
		if err != nil {
			return nil, err
		}
		for _, b := range backups {
			out = append(out, RemoteBackup{Target: target.String(), Manifest: b.Manifest})
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Manifest.CreatedAt.After(out[j].Manifest.CreatedAt.Time)
	})
	return out, nil
}

// VerifyRemote reads every backup on the target back and checks its checksums.
//
// The remote equivalent of `backup verify`, and it exists for the same reason:
// a backup nobody has read back is a hope, and copying one to a bucket does not
// change that. Opt-in per run rather than part of every backup, because it is a
// full transfer -- which is the honest cost of the claim.
//
// One id verifies one backup; no id verifies every backup on every target,
// which is what a scheduled job wants.
func VerifyRemote(ctx context.Context, d *Deps, opts FetchOptions) (Result, error) {
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return Result{}, err
	}
	owner, err := d.readerOwner(ctx, opts.TargetOptions)
	if err != nil {
		return Result{}, err
	}
	only := d.prefixOnlyFor(ctx, opts.TargetOptions)

	var checked int
	for _, target := range targets {
		backups, err := d.readBackups(ctx, target, owner, only(target))
		if err != nil {
			return Result{}, err
		}
		for _, b := range backups {
			if opts.BackupID != "" && b.Manifest.ID != opts.BackupID {
				continue
			}
			// The copy under the prefix, which every reader takes
			// (RFC 0062 decision 11).
			if err := d.Targets.Verify(ctx, b.Copies[0]); err != nil {
				return Result{}, err
			}
			checked++
		}
	}

	if checked == 0 {
		if opts.BackupID != "" {
			return Result{}, domain.BackupError(domain.ErrNotFound,
				"no backup with id %q on %s", opts.BackupID, targetSummary(targets)).
				WithHint("run `morzer backup list --remote` to see what is there")
		}
		return Result{}, domain.BackupError(domain.ErrNotFound,
			"there are no backups on %s", targetSummary(targets))
	}

	return Result{
		Summary: fmt.Sprintf("%d backup(s) on %s verified",
			checked, targetSummary(targets)),
	}, nil
}

// FetchOptions configures a fetch from a target.
type FetchOptions struct {
	TargetOptions

	// BackupID selects the backup; empty means the newest on the target.
	BackupID string
}

// FetchRemote copies a backup down from a target into the local backup store.
//
// Deliberately separate from `restore` rather than a flag on it. A backup that
// has come back from a bucket is a backup an operator wants to look at --
// `backup verify` it, read its manifest, check it is the night they meant --
// before it overwrites a database. Folding the two together would make the
// only path to a remote restore one that never pauses.
func FetchRemote(ctx context.Context, d *Deps, opts FetchOptions) (Result, error) {
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return Result{}, err
	}
	owner, err := d.readerOwner(ctx, opts.TargetOptions)
	if err != nil {
		return Result{}, err
	}

	choice, err := findRemote(ctx, d, targets, owner, opts.BackupID, d.prefixOnlyFor(ctx, opts.TargetOptions))
	if err != nil {
		return Result{}, err
	}
	target, manifest := choice.Target, choice.Manifest

	// The id decides where every local path below points, and it arrived in a
	// manifest on a target -- a file this manager may not have written. An id
	// of `../../etc` made the staging path `/etc.fetching`, which the very
	// next line hands to RemoveAll before any adapter has looked at it. The
	// adapters do refuse a traversing key, but that refusal comes later, and
	// this layer must not depend on being saved by the one below it.
	if err := safeBackupID(manifest.ID); err != nil {
		return Result{}, err
	}

	dest := filepath.Join(d.Paths.BackupsDir(), manifest.ID)
	if _, err := os.Stat(dest); err == nil {
		return Result{}, domain.BackupError(nil,
			"backup %s is already on this machine at %s", manifest.ID, dest).
			WithHint("restore it with `morzer restore --backup %s`, or remove the "+
				"local copy first if you believe it is damaged", manifest.ID)
	}

	// Into a neighbour and renamed: a fetch interrupted halfway must not
	// leave something in the backup store that `backup list` offers.
	staging := dest + ports.FetchStagingSuffix
	if err := atomicfs.RemoveAll(staging); err != nil {
		return Result{}, err
	}
	if err := d.Targets.Fetch(ctx, choice.Copies[0], staging); err != nil {
		_ = atomicfs.RemoveAll(staging)
		return Result{}, err
	}

	// Verified in the staging directory, *before* it is promoted. The transfer
	// is the new thing that can go wrong, and a backup that failed its
	// checksums must never appear in the store even briefly: `backup list`
	// reads that directory and `restore` picks from it, so promoting first and
	// verifying second left a corrupt backup selectable by the very command
	// the verification exists to protect.
	staged, err := d.verifyFetched(ctx, staging, manifest)
	if err != nil {
		_ = atomicfs.RemoveAll(staging)
		return Result{}, err
	}

	// A manifest that names no backup is given the id it was listed under.
	//
	// `backup list` reads the id out of the manifest, not out of the
	// directory it is in, so a manifest with an empty id promoted as it
	// arrived becomes a local backup listed with no id at all -- present on
	// disk and impossible to name, so `restore --backup <id>` cannot select
	// the thing the operator just fetched. The remote listing already fills
	// the id in from the directory; this writes down what it filled in.
	if staged.ID == "" {
		if err := adoptBackupID(staging, manifest.ID); err != nil {
			_ = atomicfs.RemoveAll(staging)
			return Result{}, err
		}
	}

	// Made durable before it is promoted, and the promotion after it. The
	// components' own bytes are flushed by whoever wrote them; this is the
	// directory half they cannot reach, plus the entry the rename creates.
	//
	// Every other path that promotes something into place already does this --
	// release staging fsyncs its parent, backup creation fsyncs the store and
	// its ciphertext. Fetch is the one that did not, and it is the one an
	// operator runs when they are already having a bad day: a power cut here
	// could leave the entry non-durable and take the recovery with it.
	atomicfs.SyncTree(staging)

	if err := os.Rename(staging, dest); err != nil {
		_ = atomicfs.RemoveAll(staging)
		return Result{}, domain.BackupError(err, "cannot place the fetched backup at %s", dest)
	}
	atomicfs.SyncDir(filepath.Dir(dest))
	ref := ports.BackupRef{ID: manifest.ID, Path: dest, At: manifest.CreatedAt}

	return Result{
		Summary: fmt.Sprintf("backup %s fetched from %s", manifest.ID, target),
		Data:    ref,
	}, nil
}

// safeBackupID refuses an id that would take a local path somewhere else.
//
// Ids this manager writes are timestamps. This is about the ones it reads: a
// manifest on a target is a file somebody else's machine may have written.
func safeBackupID(id string) error {
	if id == "" || id == "." || id == ".." ||
		strings.ContainsAny(id, `/\`) || strings.HasPrefix(id, ".") {
		return domain.BackupError(nil,
			"the target names a backup whose id is not a backup id: %q", id).
			WithHint("this backup was not written by this manager; do not fetch it")
	}
	return nil
}

// verifyFetched checks a staged backup before it is promoted into the store.
//
// The backup engine does it when there is one. When there is not, this does,
// and the difference matters more than it looks: the engine needs an installed
// release, and the machine where `backup fetch` is most likely to be running is
// the rebuilt one where no release is installed yet -- fetching the backup is
// what comes *before* installing one. That path used to skip verification
// entirely while the command's own help said it verified checksums, so the one
// fetch nobody could double-check by hand was the one that was never checked.
func (d *Deps) verifyFetched(
	ctx context.Context, dir string, manifest ports.BackupManifest,
) (ports.BackupManifest, error) {
	// The manifest that arrived, not the one the listing reported.
	//
	// They are usually the same file, and the difference still matters: the
	// listing was read before the transfer, from a medium this deployment
	// does not control, and what `backup list` and `restore` read afterwards
	// is the copy sitting in the directory about to be promoted. Checking the
	// earlier one meant checking a manifest nothing later reads.
	staged, err := readFetchedManifest(dir)
	if err != nil {
		return ports.BackupManifest{}, err
	}
	// Ahead of either verifier, because it is the same hazard for both: a
	// directory promoted under one id whose manifest describes another makes
	// `restore --backup <id>` read a header for a backup it is not restoring.
	if staged.ID != "" && staged.ID != manifest.ID {
		return ports.BackupManifest{}, domain.BackupError(domain.ErrDigestMismatch,
			"the backup fetched as %s carries a manifest naming %s", manifest.ID, staged.ID).
			WithHint("the target changed while it was being read, or this backup was " +
				"not written by this manager; do not restore from it")
	}
	if err := sameComponents(manifest, staged); err != nil {
		return ports.BackupManifest{}, err
	}

	if d.Backup != nil {
		// The engine reads the manifest out of the directory too, so both
		// paths verify the same file.
		return staged, d.Backup.Verify(ctx,
			ports.BackupRef{ID: manifest.ID, Path: dir, At: manifest.CreatedAt})
	}

	// The same checks the engine's own Verify makes. Digests are of the
	// stored bytes, so this needs no key -- which is the property that makes
	// it usable on a machine that has nothing yet.
	if err := staged.CheckStorage(nil); err != nil {
		return ports.BackupManifest{}, err
	}
	var problems []string
	for _, c := range staged.Components {
		path := filepath.Join(dir, filepath.FromSlash(c.Path))
		info, err := os.Stat(path)
		switch {
		case err != nil:
			problems = append(problems, c.Path+": missing")
			continue
		case c.Size > 0 && info.Size() != c.Size:
			problems = append(problems, fmt.Sprintf("%s: size is %d, manifest says %d",
				c.Path, info.Size(), c.Size))
			continue
		case c.SHA256 == "":
			continue
		}
		sum, err := atomicfs.DigestFile(path)
		if err != nil {
			problems = append(problems, c.Path+": unreadable")
			continue
		}
		// SameDigest, not a string comparison: it lowercases and drops a
		// `sha256:` prefix, which the engine's Verify and the remote one
		// both do. A plain `!=` here made the same backup verify on the
		// target and fail the moment it landed -- and "your only backup is
		// damaged" is the worst sentence to be wrong about, on the machine
		// where it is the only copy left.
		if !atomicfs.SameDigest(sum, c.SHA256) {
			problems = append(problems, c.Path+": checksum does not match the manifest")
		}
	}
	if len(problems) > 0 {
		return ports.BackupManifest{}, domain.BackupError(domain.ErrDigestMismatch,
			"the fetched backup %s does not match its manifest: %s",
			manifest.ID, strings.Join(problems, "; ")).
			WithHint("the copy on the target is damaged, or the transfer was; " +
				"run `morzer backup verify --remote` to see which")
	}
	return staged, nil
}

// logicalSizeText is a record's logical size as sameComponents compares and
// names it, absence included.
func logicalSizeText(n *int64) string {
	if n == nil {
		return "no logical size"
	}
	return strconv.FormatInt(*n, 10) + " bytes"
}

// sameComponents refuses a backup whose parts changed between being listed and
// being fetched.
//
// Both reads are of the same file on the same medium, so in the ordinary case
// there is nothing to compare. The case worth refusing is the one where they
// differ: a fetch copies what the manifest it reads names, so a manifest
// rewritten in between -- keeping its id, dropping a component -- produces a
// directory that is internally consistent, verifies against itself, and is
// missing a part of the backup the operator was shown. Verified, complete and
// short by one component is the worst of the three states to promote, because
// nothing downstream will ever question it again.
func sameComponents(listed, staged ports.BackupManifest) error {
	index := func(m ports.BackupManifest) map[string]ports.ComponentRecord {
		out := make(map[string]ports.ComponentRecord, len(m.Components))
		for _, c := range m.Components {
			out[c.Path] = c
		}
		return out
	}
	want, got := index(listed), index(staged)

	var problems []string
	for path, c := range want {
		switch arrived, ok := got[path]; {
		case !ok:
			problems = append(problems, path+": named by the listing and not by the copy that arrived")
		case c.Size != arrived.Size:
			problems = append(problems, fmt.Sprintf(
				"%s: the listing said %d bytes, the copy that arrived says %d",
				path, c.Size, arrived.Size))
		// A checksum in one reading and none in the other is a
		// disagreement too, and the one that matters most: verification
		// skips a component whose record carries no checksum, so a
		// manifest rewritten to drop them keeps every size intact and
		// turns the digest pass into a loop that checks nothing. Comparing
		// only two non-empty digests left the cheapest possible edit
		// unopposed.
		case c.SHA256 != arrived.SHA256 &&
			!atomicfs.SameDigest(c.SHA256, arrived.SHA256):
			problems = append(problems, path+": the two readings of the manifest disagree on its checksum")
		// How a component is read (RFC 0081 decision 12): sizes and
		// digests are of the stored bytes, so a rewrite that changes only
		// these keeps both intact and changes what a restore stages.
		case c.Compression != arrived.Compression:
			problems = append(problems, fmt.Sprintf(
				"%s: the listing says it is compressed as %q, the copy that arrived says %q",
				path, c.Compression, arrived.Compression))
		case logicalSizeText(c.LogicalSize) != logicalSizeText(arrived.LogicalSize):
			problems = append(problems, fmt.Sprintf(
				"%s: the listing says it decompresses to %s, the copy that arrived says %s",
				path, logicalSizeText(c.LogicalSize), logicalSizeText(arrived.LogicalSize)))
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			problems = append(problems, path+": in the copy that arrived and not in the listing")
		}
	}
	if len(problems) == 0 {
		return nil
	}

	slices.Sort(problems)
	return domain.BackupError(domain.ErrDigestMismatch,
		"the backup %s changed on the target while it was being fetched: %s",
		listed.ID, strings.Join(problems, "; ")).
		WithHint("read it again with `morzer backup list --remote`; something is " +
			"writing to that target, and what arrived here is not what was offered")
}

// adoptBackupID records an id in a staged manifest that carries none.
//
// Edited as a JSON object rather than through the manifest struct, so a field
// this manager does not know about is not dropped on the way through. The
// backup is still in its staging directory, so this rewrites nothing anybody
// can yet read.
func adoptBackupID(dir, id string) error {
	path := filepath.Join(dir, ports.BackupManifestFileName)

	data, err := os.ReadFile(path)
	if err != nil {
		return domain.BackupError(err, "cannot read the fetched %s",
			ports.BackupManifestFileName)
	}

	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return domain.BackupError(err, "the fetched %s is not a valid backup manifest",
			ports.BackupManifestFileName)
	}
	raw["id"] = id

	out, err := json.Marshal(raw)
	if err != nil {
		return domain.Internal(err, "cannot record the id of the fetched backup")
	}
	// atomicfs rather than os.WriteFile: this rewrites the manifest of a
	// backup that is about to be promoted, and a truncate-then-write
	// interrupted by a crash would leave the staged manifest neither the old
	// content nor the new.
	if err := atomicfs.WriteFile(path, out, 0o600); err != nil {
		return domain.BackupError(err, "cannot record the id of the fetched backup")
	}
	return nil
}

// readFetchedManifest reads the manifest out of a staged backup.
//
// Bounded, like every other read of a manifest that came from a target: it is
// kilobytes of JSON, and a target that answers with something else must not be
// able to exhaust this machine's memory on the way to being refused.
func readFetchedManifest(dir string) (ports.BackupManifest, error) {
	path := filepath.Join(dir, ports.BackupManifestFileName)

	f, err := os.Open(path)
	if err != nil {
		return ports.BackupManifest{}, domain.BackupError(err,
			"the fetched backup has no readable %s", ports.BackupManifestFileName).
			WithHint("a backup without its manifest is not restorable; " +
				"run `morzer backup list --remote` to see what the target holds")
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return ports.BackupManifest{}, domain.BackupError(err, "cannot read %s", path)
	}

	var manifest ports.BackupManifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return ports.BackupManifest{}, domain.BackupError(err,
			"the fetched %s is not a valid backup manifest", ports.BackupManifestFileName).
			WithHint("this backup was not written by this manager; do not restore from it")
	}
	return manifest, nil
}

// findRemote locates a backup across the targets, or the newest one when no id
// was given, among the owner's backups. With no installation and several on
// the targets, pickBackup refuses rather than guess (RFC 0062 decision 5).
func findRemote(
	ctx context.Context, d *Deps, targets []ports.TargetRef, owner backupOwner, id string,
	only func(ports.TargetRef) bool,
) (remoteChoice, error) {
	var listed []remoteChoice
	for _, target := range targets {
		backups, err := d.readBackups(ctx, target, owner, only(target))
		if err != nil {
			return remoteChoice{}, err
		}
		for _, b := range backups {
			c := remoteChoice{Target: target, Manifest: b.Manifest, Copies: b.Copies}
			// With the installation known, the first target holding the
			// id has it: no other installation's backup can be named
			// alike, so a later target that is down must not fail the
			// fetch.
			if id != "" && owner.complete() && b.Manifest.ID == id {
				return c, nil
			}
			listed = append(listed, c)
		}
	}

	choice, err := pickBackup(listed, id)
	if err == nil || !errors.Is(err, domain.ErrNotFound) {
		return choice, err
	}
	if id != "" {
		return remoteChoice{}, domain.BackupError(domain.ErrNotFound,
			"no backup with id %q on %s", id, targetSummary(targets)).
			WithHint("run `morzer backup list --remote` to see what is there")
	}
	return remoteChoice{}, domain.BackupError(domain.ErrNotFound,
		"there are no backups on %s", targetSummary(targets))
}

// describeTargetCount renders "1 target" or "3 targets".
func describeTargetCount(n int) string {
	if n == 1 {
		return "1 target"
	}
	return fmt.Sprintf("%d targets", n)
}

// pushPreUpdateBackup copies the backup guarding an update to the configured
// targets, and warns rather than failing when it cannot.
//
// It has to be pushed. This is the backup an operator restores from when an
// update goes wrong, and leaving it on the machine alone means the one moment
// the deployment is most fragile is the one moment its backup is least durable.
// Without this, `doctor` would also report a stale target after every update --
// correctly, which is how the gap was found.
//
// But a failure here is a warning, not a failed update, and the asymmetry with
// `morzer backup` is deliberate. That operation exists to produce a durable
// backup, so a copy that never left the machine means it did not do its job.
// This one exists to install a release; the local copy is what a rollback on
// this machine uses, and refusing to update because a USB disk was unplugged
// would block the security fix an operator is trying to apply. The gap is
// reported instead -- by the warning here, and by `doctor` until it is closed
// with `morzer backup push`.
func (d *Deps) pushPreUpdateBackup(
	ctx context.Context, st *engine.State, inst domain.Installation, ref ports.BackupRef,
) {
	if d.Targets == nil || !inst.Backup.HasTargets() {
		return
	}

	targets, err := d.resolveTargets(ctx, inst)
	if err != nil {
		st.Warn("the pre-update backup could not be copied off this machine: %s",
			domain.AsError(err).Message)
		return
	}

	// Every target is attempted. Stopping at the first failure hid the state
	// of the rest, so an operator fixing one unreachable target could not tell
	// whether the others had worked.
	var failed []string
	var pushed []ports.RemoteRef
	for _, target := range targets {
		if _, err := d.pushInstallationBackup(ctx, inst, target, ref); err != nil {
			st.Warn("the pre-update backup is on this machine but could not be "+
				"copied to %s: %s. Run `morzer backup push %s` once it is reachable",
				target, domain.AsError(err).Message, ref.ID)
			failed = append(failed, target.String())
			continue
		}
		pushed = append(pushed, ports.RemoteRef{Target: target, ID: ref.ID})
	}
	// Retention after the update prunes only where the copy landed.
	st.Set(engine.KeyPushedBackups, pushed)
	if len(failed) < len(targets) {
		st.Detail("%s, copied to %d of %d target(s)", ref.ID, len(targets)-len(failed), len(targets))
	}
}
