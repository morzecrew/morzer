package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
)

// backupOwner names the installation a read of a target is for (RFC 0062).
//
// Both set: the installation on this machine, or one named by --installation
// and --product. An id alone: one named by --installation, whose product the
// keys under `backups/` say. Neither: every installation the target holds,
// which is a read on a machine with none.
type backupOwner struct {
	Product        string
	InstallationID string
}

func ownerOf(inst domain.Installation) backupOwner {
	return backupOwner{Product: inst.Product, InstallationID: inst.ID}
}

// complete reports whether the owner names one prefix outright.
func (o backupOwner) complete() bool { return o.Product != "" && o.InstallationID != "" }

// owns reports whether a manifest is this owner's. Wherever it sits: a manifest
// under an installation's prefix that names another is not that installation's
// to list, verify or prune.
func (o backupOwner) owns(m ports.BackupManifest) bool {
	return (o.InstallationID == "" || m.InstallationID == o.InstallationID) &&
		(o.Product == "" || m.Product == o.Product)
}

// installationTarget is where an installation's backups go on a target.
func installationTarget(root ports.TargetRef, product, installationID string) (ports.TargetRef, error) {
	prefix, err := domain.BackupPrefix(product, installationID)
	if err != nil {
		return ports.TargetRef{}, err
	}
	return root.Under(prefix), nil
}

// targetBackup is one backup a target holds, with every place it is: the copy
// under its installation's prefix first, then one an older manager left at the
// root (RFC 0062 decision 11).
type targetBackup struct {
	Manifest ports.BackupManifest
	Copies   []ports.RemoteRef
}

// installationKey says whose a backup is.
func installationKey(m ports.BackupManifest) string { return m.Product + "/" + m.InstallationID }

// readBackups lists the owner's backups on one target, in both layouts, newest
// first: the owner's prefix, then the root, keeping only the manifests the
// owner owns (RFC 0062 §5.2). A root listing never sees a backup under a
// prefix, which sits more than one level down.
//
// An owner that names no prefix outright finds the prefixes first, from the
// keys under `backups/` (§5.4).
//
// A prefix-only target is never read at the root (decision 3), so a credential
// limited to the prefix reads it, and the backups an older manager left there
// are not listed, fetched or pruned. Nor, for a week, is a root whose last
// listing found none of the owner's there (#721).
func (d *Deps) readBackups(
	ctx context.Context, root ports.TargetRef, owner backupOwner, prefixOnly bool,
) ([]targetBackup, error) {
	var places []ports.TargetRef
	if owner.complete() {
		ref, err := installationTarget(root, owner.Product, owner.InstallationID)
		if err != nil {
			return nil, err
		}
		places = append(places, ref)
	} else {
		found, err := d.installationsOn(ctx, root, owner)
		if err != nil {
			return nil, err
		}
		places = append(places, found...)
	}
	// A root found to hold none of the owner's backups is not listed again
	// for a week: only managers before 0.20.0 wrote there (#721).
	readRoot := !prefixOnly && (!owner.complete() || !d.rootClean(owner, root))
	if readRoot {
		places = append(places, root)
	}

	var out []targetBackup
	index := map[string]int{}
	for i, place := range places {
		atRoot := readRoot && i == len(places)-1
		manifests, err := d.Targets.List(ctx, place)
		if err != nil {
			if atRoot {
				// Everything above it answered, so this is the one
				// listing a credential limited to the prefix refuses.
				// Never a shorter list: nothing downstream can tell
				// one from a whole one.
				return nil, domain.BackupError(err,
					"cannot list the root of %s, where older managers kept backups", root).
					WithHint("if its credential is limited to this installation's prefix, read it " +
						"only there: `morzer backup target add --prefix-only` for a configured " +
						"target, or --prefix-only with --target")
			}
			return nil, err
		}
		if atRoot && owner.complete() {
			d.noteRoot(ctx, owner, root, !slices.ContainsFunc(manifests, owner.owns))
		}
		for _, m := range manifests {
			if !owner.owns(m) {
				continue
			}
			copyRef := ports.RemoteRef{Target: place, ID: m.ID}
			key := installationKey(m) + "/" + m.ID
			if i, seen := index[key]; seen {
				out[i].Copies = append(out[i].Copies, copyRef)
				continue
			}
			index[key] = len(out)
			out = append(out, targetBackup{Manifest: m, Copies: []ports.RemoteRef{copyRef}})
		}
	}

	// The order List uses, ties by id descending, so retention reads the same
	// order it always has.
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].Manifest, out[j].Manifest
		if a.CreatedAt.Equal(b.CreatedAt.Time) {
			return a.ID > b.ID
		}
		return a.CreatedAt.After(b.CreatedAt.Time)
	})
	return out, nil
}

// rootRecheck is how long a root found to hold none of this installation's
// backups goes unlisted: doctor, daily, lists it again after it (#721).
const rootRecheck = 7 * 24 * time.Hour

// rootClean reports whether a listing of root under rootRecheck ago found
// none of owner's backups there. A record that cannot be read is none: the
// root is listed, as before.
func (d *Deps) rootClean(owner backupOwner, root ports.TargetRef) bool {
	at, ok := d.backupRoots()[rootKey(owner, root)]
	age := d.now().Sub(at.Time)
	return ok && age >= 0 && age < rootRecheck
}

// rootKey names a root in the record for one owner: a root clean of one
// installation's backups may hold another's, which an import reads.
func rootKey(owner backupOwner, root ports.TargetRef) string {
	return owner.Product + "/" + owner.InstallationID + " " + domain.BackupPushKey(root.Canonical())
}

// noteRoot records whether a listing of root found it clean of owner's
// backups. Best effort: an unrecorded root is listed again.
func (d *Deps) noteRoot(ctx context.Context, owner backupOwner, root ports.TargetRef, clean bool) {
	record := d.backupRoots()
	key := rootKey(owner, root)
	if _, had := record[key]; !clean && !had {
		return
	}
	if clean {
		record[key] = domain.NewTime(d.now())
	} else {
		delete(record, key)
	}
	data, err := json.Marshal(record)
	if err == nil {
		err = atomicfs.WriteFile(d.Paths.BackupRootsFile(), append(data, '\n'), 0o640)
	}
	if err != nil {
		logging.FromContext(ctx).Debug("cannot record a listed root", "error", err)
	}
}

// backupRoots reads the record noteRoot writes, keyed by the owner and, as
// RFC 0061's push record is, by the target's canonical URL hashed.
func (d *Deps) backupRoots() map[string]domain.Time {
	record := map[string]domain.Time{}
	if data, err := os.ReadFile(d.Paths.BackupRootsFile()); err == nil {
		// A fault can leave the entries decoded before it: none of them count.
		if json.Unmarshal(data, &record) != nil {
			return map[string]domain.Time{}
		}
	}
	return record
}

// installationsOn finds the installation prefixes a target holds, narrowed to
// what the owner names: every key under `backups/`, or `backups/<product>/`,
// read for its `<product>/<installation-id>` (RFC 0062 decision 13).
func (d *Deps) installationsOn(ctx context.Context, root ports.TargetRef, owner backupOwner) ([]ports.TargetRef, error) {
	if d.Objects == nil {
		return nil, domain.Internal(nil, "no object store was wired to find the installations on a target")
	}
	// No trailing slash: an object key never ends in one, and the stores
	// match a prefix by path segment.
	prefix := domain.BackupsPrefix
	if owner.Product != "" {
		prefix += "/" + owner.Product
	}
	keys, err := d.Objects.ObjectKeys(ctx, root, prefix)
	if err != nil {
		return nil, domain.BackupError(err,
			"cannot list %s/ on %s to find the installations it holds", prefix, root).
			WithHint("name one with --installation <id> and --product <name>, which reads " +
				"its prefix outright")
	}

	seen := map[string]bool{}
	var out []ports.TargetRef
	for _, key := range keys {
		// backups/<product>/<installation-id>/<backup-id>/backup.json
		parts := strings.Split(key, "/")
		if len(parts) != 5 || parts[0] != domain.BackupsPrefix || parts[4] != ports.BackupManifestFileName {
			continue
		}
		product, id := parts[1], parts[2]
		if (owner.Product != "" && product != owner.Product) ||
			(owner.InstallationID != "" && id != owner.InstallationID) ||
			seen[product+"/"+id] {
			continue
		}
		ref, err := installationTarget(root, product, id)
		if err != nil {
			// Not a prefix this manager writes, so not one it reads.
			continue
		}
		seen[product+"/"+id] = true
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// readerOwner is whose backups a reader on this machine reads (RFC 0062
// decisions 4 and 13).
//
// The installation here, when there is one, and --installation may only name
// it: another installation's backups are reached through `installation import
// --from-backup`, which replaces this one. With none, whatever the flags name.
//
// Only an installation that is not there reads as none. One that is there and
// cannot be read is this machine's all the same, and reading the target as a
// machine with none could hand it a neighbour's backup, so it takes
// --installation to say whose.
func (d *Deps) readerOwner(ctx context.Context, opts TargetOptions) (backupOwner, error) {
	named := backupOwner{Product: opts.Product, InstallationID: opts.Installation}
	if err := d.noSelection(); err != nil {
		return backupOwner{}, err
	}
	exists, err := d.State.InstallationExists(ctx)
	if err == nil && !exists {
		// The state a recovery starts in, as targetsFor has it.
		return named, nil
	}
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		if opts.Installation != "" {
			return named, nil
		}
		return backupOwner{}, domain.BackupError(err,
			"cannot tell whose backups to read on the target: this machine's installation cannot be read").
			WithHint("name it with --installation <id> to read the target as a machine with no installation")
	}
	if opts.Installation != "" && opts.Installation != inst.ID {
		return backupOwner{}, domain.Usage(
			"this machine's installation is %s, and --installation names %s",
			inst.ID, opts.Installation).
			WithHint("another installation's backups are read by `morzer installation import " +
				"--from-backup --installation <id>`, which replaces this one")
	}
	return ownerOf(inst), nil
}

// remoteChoice is one backup a reader picked, and where it is.
type remoteChoice struct {
	Target   ports.TargetRef
	Manifest ports.BackupManifest
	Copies   []ports.RemoteRef
}

// pickBackup chooses the backup id names, or the newest, among backups listed
// across targets (RFC 0062 decision 5, as departed from in
// .telltale/specs/0062-backups-of-each-installation-under-a-prefix-of-its-own/phases/p1.yaml).
//
// When the candidates belong to several installations, it refuses and names
// them, newest backup first: with no id, which installation's newest is a
// guess, and with an id that several hold, so is which one's backup it is. An
// id only one installation holds names it.
func pickBackup(listed []remoteChoice, id string) (remoteChoice, error) {
	var candidates []remoteChoice
	for _, c := range listed {
		if id == "" || c.Manifest.ID == id {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return remoteChoice{}, domain.BackupError(domain.ErrNotFound, "no such backup")
	}

	// Newest first across every target, ties by id descending, the order
	// each target's list already has.
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i].Manifest, candidates[j].Manifest
		if a.CreatedAt.Equal(b.CreatedAt.Time) {
			return a.ID > b.ID
		}
		return a.CreatedAt.After(b.CreatedAt.Time)
	})

	var owners []string
	newest := map[string]ports.BackupManifest{}
	for _, c := range candidates {
		key := installationKey(c.Manifest)
		if _, seen := newest[key]; !seen {
			owners = append(owners, key)
			newest[key] = c.Manifest
		}
	}
	if len(owners) > 1 {
		names := make([]string, len(owners))
		for i, key := range owners {
			m := newest[key]
			names[i] = fmt.Sprintf("%s of %s, newest %s", m.InstallationID, m.Product, m.ID)
		}
		what := "the backups of"
		if id != "" {
			what = "backup " + id + " for"
		}
		return remoteChoice{}, domain.Usage("the target holds %s %d installations", what, len(owners)).
			WithHint("name one with --installation <id>: %s", strings.Join(names, "; "))
	}
	return candidates[0], nil
}

// pushInstallationBackup copies a backup under its installation's prefix on a
// target (RFC 0062 decision 1). The ref it returns is where the copy is, also
// when the push fails, so a cleanup removes what the push wrote; it is zero
// only when no prefix could be built, and nothing was written.
func (d *Deps) pushInstallationBackup(
	ctx context.Context, inst domain.Installation, target ports.TargetRef, ref ports.BackupRef,
) (ports.RemoteRef, error) {
	if err := ownedBackup(inst, ref); err != nil {
		return ports.RemoteRef{}, err
	}
	dest, err := installationTarget(target, inst.Product, inst.ID)
	if err != nil {
		return ports.RemoteRef{}, err
	}
	at := ports.RemoteRef{Target: dest, ID: ref.ID}
	if _, err := d.Targets.Push(ctx, dest, ref.Path, ref.ID); err != nil {
		return at, err
	}
	return at, nil
}

// lookedUnder names where a reader looked for an owner's prefixes, for a hint
// that has found nothing (RFC 0062 decision 6).
func lookedUnder(o backupOwner) string {
	switch {
	case o.complete():
		return "under " + domain.BackupsPrefix + "/" + o.Product + "/" + o.InstallationID + "/"
	case o.Product != "":
		return "under " + domain.BackupsPrefix + "/" + o.Product + "/"
	default:
		return "under " + domain.BackupsPrefix + "/"
	}
}

// ownedBackup refuses to push a backup whose manifest names another
// installation. One taken before an import replaced the installation here is
// still on the machine, and under this installation's prefix it would sit
// where no reader offers it, since readers keep only the manifests that name
// their installation.
func ownedBackup(inst domain.Installation, ref ports.BackupRef) error {
	path := filepath.Join(ref.Path, ports.BackupManifestFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return domain.BackupError(err, "cannot read the manifest of backup %s", ref.ID)
	}
	var m ports.BackupManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return domain.BackupError(err, "backup %s has no valid manifest at %s", ref.ID, path)
	}
	if m.InstallationID == inst.ID && m.Product == inst.Product {
		return nil
	}
	return domain.BackupError(nil,
		"backup %s belongs to installation %s of %s, not to this machine's, %s",
		ref.ID, m.InstallationID, m.Product, inst.ID).
		WithHint("it was taken before this installation was replaced; a copy under this " +
			"installation's prefix would be one no reader offers, so it is not pushed")
}

// prefixOnly is whether a target is read only under the installation's
// prefix: as the installation records it, or as --prefix-only says (RFC 0062
// decision 15). The flag can only narrow a read, so it is honoured for a
// configured target too.
func prefixOnly(targets []domain.BackupTargetConfig, ref ports.TargetRef, flag bool) bool {
	if flag {
		return true
	}
	for _, cfg := range targets {
		parsed, err := ports.TargetURL(cfg.URL)
		if err == nil && parsed.Canonical() == ref.Canonical() {
			return cfg.PrefixOnly
		}
	}
	return false
}

// prefixOnlyFor answers prefixOnly for the targets a read-only command
// addresses. The installation is read for its settings when it can be, which
// is not on a machine being recovered.
func (d *Deps) prefixOnlyFor(ctx context.Context, opts TargetOptions) func(ports.TargetRef) bool {
	var configured []domain.BackupTargetConfig
	if inst, err := d.loadInstallation(ctx); err == nil {
		configured = inst.Backup.Targets
	}
	return func(ref ports.TargetRef) bool { return prefixOnly(configured, ref, opts.PrefixOnly) }
}
