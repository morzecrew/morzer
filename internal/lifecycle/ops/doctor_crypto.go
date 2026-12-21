package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
)

// The report of what protects each purpose (RFC 0076 §5.4, P1): one check per
// purpose, its columns in the message. Each reads local state alone, so the
// console's doctor runs them too, and names counts, kinds, suites and key ids,
// never a whole key.
//
// A purpose with no crypto section is in its lowest mode, which requires
// nothing, so `unknown` is reported and is no problem there. Its one warning
// is a secret state whose keys are of more than one suite: it opens through
// its classical keys alone (RFC 0077 decision 1). A secrets floor of hybrid
// requires its evidence: keys below it or a failed probe fail, and evidence
// that could not be gathered warns, never ok (RFC 0076 §5.1, 5).

// unconfigured is the configured column before the crypto section exists.
const unconfigured = "compatible (no crypto section)"

// checkSecretMigration reports a migration of the secret state that is not
// done: a commit's intent left behind fails, old files kept warn until
// --finish removes them, and backups taken before the migration are counted,
// since only the old set's recovery and operator keys open them, a backup
// being encrypted to the whole set (RFC 0077 row 8; log, PR 2b).
func (d *Deps) checkSecretMigration(inst domain.Installation, migrator ports.SecretSuiteMigrator) preflight.Check {
	return preflight.Check{
		ID:          "secrets.migration",
		Category:    preflight.CategorySecrets,
		Description: "a migration of the secret state is finished",
		// Fatal for the intent alone, which refuses every write until
		// resumed; what --finish leaves only warns.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			// The kept files, then the intent, then the record: the order a
			// commit reverses, renaming under its intent and recording the
			// floor before the intent goes. Files with no intent left behind
			// them are therefore in a record read after both.
			left, leftErr := migrator.PreviousLeft()
			pending, err := migrator.MigrationPending()
			if err != nil {
				return preflight.Warn("", "cannot read the migration's intent: %s", domain.AsError(err).Message)
			}
			if pending {
				return preflight.Fail("finish it with `morzer secret recipients migrate --resume`",
					"a migration of the secret state did not finish its commit")
			}
			if leftErr != nil {
				return preflight.Warn("", "cannot read what the migration kept: %s", domain.AsError(leftErr).Message)
			}
			// doctor read the installation before its checks, which a
			// migration may have committed since.
			if (inst.Crypto.SecretsMode() != domain.CryptoHybrid || inst.Crypto.Secrets == nil) && len(left) > 0 {
				if fresh, err := d.State.LoadInstallation(ctx); err == nil {
					inst = fresh
				}
			}
			if inst.Crypto.SecretsMode() != domain.CryptoHybrid || inst.Crypto.Secrets == nil {
				if len(left) == 0 {
					return preflight.OK("no migration recorded")
				}
				// An import that lowered the floor replaced the record that
				// --finish reads, and not the files the migration kept.
				return preflight.Warn("remove them by hand once no backup you keep needs them: "+
					"nothing that finishes a migration runs on an installation that does not record one",
					"a migration's old machine identity and secret state are still kept, though the installation "+
						"no longer records it: %s", strings.Join(left, ", "))
			}
			since := inst.Crypto.Secrets.Since
			if len(left) > 0 {
				kept := strings.Join(left, ", ")
				remedy := "remove them with `morzer secret recipients migrate --finish`"
				ref, _, err := d.backupSince(ctx, since)
				switch {
				case err != nil:
					// --finish would stop at the same error.
					return preflight.Warn(domain.AsError(err).Hint, "the old machine identity and secret state "+
						"are still kept: %s; cannot list the backups: %s", kept, domain.AsError(err).Message)
				case ref.IsZero():
					remedy = "take a backup with `morzer backup`, then run `morzer secret recipients migrate --finish`"
				}
				return preflight.Warn(remedy, "the old machine identity and secret state are still kept: %s", kept)
			}
			older, err := d.backupsBefore(ctx, since)
			if err != nil {
				return preflight.Warn("", "cannot list the backups: %s", domain.AsError(err).Message)
			}
			at := since.UTC().Format(time.RFC3339)
			if older == 0 {
				return preflight.OK("migrated %s; no retained backup predates it, so every backup kept "+
					"here opens with the new keys", at)
			}
			// Each was encrypted to the set of its day, which the new keys
			// are not part of; which old keys open it depends on that day.
			return preflight.OK("migrated %s; %d retained backups predate it, which the new keys do not "+
				"open: keep the old recovery keys while those backups are kept", at, older)
		},
	}
}

// checkIdentityAside reports a machine identity `installation import
// --lower-floor secrets` moved aside (RFC 0077 rows 20 and 22). Nothing
// deletes it: what was encrypted to it before the import still opens with it.
func (d *Deps) checkIdentityAside() preflight.Check {
	return preflight.Check{
		ID:          "secrets.identity-aside",
		Category:    preflight.CategorySecrets,
		Description: "no machine identity is kept aside by an import",
		Run: func(ctx context.Context) events.CheckResult {
			// Read rather than globbed: Glob reports an unreadable
			// directory as one holding nothing.
			identity := d.Paths.AgeIdentityFile()
			entries, err := os.ReadDir(filepath.Dir(identity))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return preflight.Warn("", "cannot look for an identity moved aside: %s", err)
			}
			var aside []string
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), filepath.Base(identity)+".lowered-") {
					aside = append(aside, filepath.Join(filepath.Dir(identity), e.Name()))
				}
			}
			if len(aside) == 0 {
				return preflight.OK("none")
			}
			// An import stopped after the move is finished by running it
			// again (RFC 0077 row 22).
			if unfinished, err := d.State.UnfinishedOperations(ctx); err == nil &&
				slices.ContainsFunc(unfinished, func(rec domain.OperationRecord) bool { return rec.Type == domain.OpTypeImport }) {
				// Named, as the bare clear acknowledges the first record
				// held, not necessarily this one (#877): the import whose
				// journal says it moved a file found here. One killed
				// before its record said so is named by none, and status
				// names each record held.
				clear := "then clear its record as `morzer status` names it"
				for _, rec := range unfinished {
					if rec.Type == domain.OpTypeImport && slices.Contains(aside, rec.Flags["identity_aside"]) {
						clear = fmt.Sprintf("then `morzer status --clear-intervention=%s`", rec.ID)
						break
					}
				}
				return preflight.Warn("run the same `morzer installation import --force` again to finish it, "+clear,
					"an import moved the machine identity aside to %s and did not finish", strings.Join(aside, ", "))
			}
			return preflight.Warn("remove it once no backup or export you keep needs it",
				"the identity an import that lowered the secrets floor moved aside is still kept: %s",
				strings.Join(aside, ", "))
		},
	}
}

// backupsBefore counts the local backups taken before since.
func (d *Deps) backupsBefore(ctx context.Context, since domain.Time) (int, error) {
	if d.Backup == nil {
		return 0, domain.BackupError(domain.ErrUnsupported, "no backup engine is configured")
	}
	refs, err := d.Backup.List(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, ref := range refs {
		if ref.At.Before(since.Time) {
			n++
		}
	}
	return n, nil
}

// cryptoChecks are the report's checks. probed is what secrets.sops-hybrid
// found earlier in the same run, read when crypto.secrets runs.
func (d *Deps) cryptoChecks(inst domain.Installation, probed *events.CheckResult) []preflight.Check {
	checks := []preflight.Check{
		cryptoCheck("secrets", "what protects the secret state", func(ctx context.Context) events.CheckResult {
			recipients, err := d.Secrets.Recipients(ctx)
			found, mixed := secretsFound(recipients, err)
			configured, proved := unconfigured, "recovery proved not recorded"
			if s := inst.Crypto; s != nil && s.Secrets != nil {
				configured = string(s.SecretsMode())
				if !s.Secrets.RecoveryProved.IsZero() {
					proved = "recovery proved " + s.Secrets.RecoveryProved.UTC().Format(time.RFC3339)
				}
			}
			msg := columns(configured, found, probeVerified(*probed), proved)
			// The floor requires its evidence, so `unknown` is not `pass`
			// (RFC 0076 §5.1, 5): a key below it or a failed probe fails,
			// as the migration refuses either (RFC 0077 §5.3), and what
			// could not be read warns, as this file grades every read.
			if inst.Crypto.SecretsMode() == domain.CryptoHybrid {
				switch {
				case err == nil && !allOfSuite(recipients, agecrypt.SuiteHybrid):
					return preflight.Fail("the floor is hybrid, so every key must be "+string(agecrypt.SuiteHybrid)+
						": `morzer secret recipients list` names each", "%s", msg)
				case probed.Status != "" && probed.Status != events.CheckOK:
					return preflight.Fail(fmt.Sprintf("install sops %s or later, the version hybrid age keys are tested with", sopsFloor),
						"%s", msg)
				case err != nil || probed.Status == "":
					return preflight.Warn("", "%s", msg)
				}
				return preflight.OK("%s", msg)
			}
			if mixed {
				return preflight.Warn("keep keys of one suite: remove the others with `morzer secret recipients remove`",
					"%s", msg)
			}
			return preflight.OK("%s", msg)
		}),
		cryptoCheck("release", "what protects the releases this installation installs", func(ctx context.Context) events.CheckResult {
			return preflight.OK("%s", columns(unconfigured, keyList(inst.Policy.SigningKeys), d.releaseVerified(ctx, inst)))
		}),
		cryptoCheck("manager", "what protects a self-update", func(context.Context) events.CheckResult {
			var keys []string
			if d.ManagerUnpacker != nil {
				keys = d.ManagerUnpacker.Keys()
			}
			return preflight.OK("%s", columns("compatible (compiled in)", keyList(keys), "unknown"))
		}),
		cryptoCheck("machine", "what protects what this machine signs", func(context.Context) events.CheckResult {
			return preflight.OK("%s", columns(unconfigured, keyList(nonEmpty(inst.Signing.PublicKey, inst.Signing.PQKey)), "unknown"))
		}),
		cryptoCheck("authority", "what protects the documents this machine follows", func(context.Context) events.CheckResult {
			return preflight.OK("%s", columns(unconfigured, keyList(inst.Sync.Authority), authorityVerified(inst.Sync)))
		}),
	}
	// crypto.secrets is fatal so a hybrid floor's failure is not reported as
	// a warning; with no floor it never fails.
	checks[0].Fatal = true
	return checks
}

func cryptoCheck(purpose, description string, run func(context.Context) events.CheckResult) preflight.Check {
	return preflight.Check{ID: "crypto." + purpose, Category: preflight.CategoryCrypto, Description: description, Run: run}
}

// columns is a purpose's columns in §5.4's order.
func columns(configured, found, verified string, more ...string) string {
	return strings.Join(append([]string{"configured " + configured, "found " + found, "verified " + verified}, more...), "; ")
}

// secretsFound counts the header's keys by kind and by suite, and says whether
// they parse to more than one suite. Kinds are as Recipients gives them, and
// err is what Recipients returned with them.
func secretsFound(recipients []ports.Recipient, err error) (string, bool) {
	if err != nil {
		return fmt.Sprintf("unknown (cannot read the recipients: %s)", domain.AsError(err).Message), false
	}
	if len(recipients) == 0 {
		return "none", false
	}
	kinds := map[ports.RecipientKind]int{}
	suites := map[string]int{}
	for _, r := range recipients {
		kinds[r.Kind]++
		suite := "unknown"
		if _, s, err := agecrypt.ParseRecipient(r.PublicKey); err == nil {
			suite = string(s)
		}
		suites[suite]++
	}

	var byKind []string
	for _, kind := range []ports.RecipientKind{ports.RecipientMachine, ports.RecipientRecovery, ports.RecipientOperator} {
		if kinds[kind] > 0 {
			byKind = append(byKind, fmt.Sprintf("%d %s", kinds[kind], kind))
		}
	}
	found := fmt.Sprintf("%d %s: %s", len(recipients), plural(len(recipients), "recipient"), strings.Join(byKind, ", "))
	if len(suites) == 1 {
		for suite := range suites {
			return found + ", all " + suite, false
		}
	}
	// age-x25519 before age-mlkem768x25519, and unknown last.
	names := make([]string, 0, len(suites))
	for suite := range suites {
		names = append(names, suite)
	}
	sort.Slice(names, func(i, j int) bool {
		if (names[i] == "unknown") != (names[j] == "unknown") {
			return names[j] == "unknown"
		}
		return names[i] > names[j]
	})
	var bySuite []string
	for _, suite := range names {
		bySuite = append(bySuite, fmt.Sprintf("%d %s", suites[suite], suite))
	}
	_, unknown := suites["unknown"]
	parsed := len(suites)
	if unknown {
		parsed--
	}
	return found + "; " + strings.Join(bySuite, ", "), parsed > 1
}

// probeVerified is the verified column for secrets: what secrets.sops-hybrid
// found in this run, which is evidence where `sops --version` is not.
func probeVerified(probed events.CheckResult) string {
	switch probed.Status {
	case events.CheckOK:
		return probed.Message
	case "":
		return "unknown (nothing probed sops in this run)"
	default:
		return "failed: " + probed.Message
	}
}

// releaseVerified is the signature the release record says was verified when
// the installed release was staged. It holds a minisign key id alone, so any
// other suite the installation trusts is not recorded (RFC 0078 log, D8).
func (d *Deps) releaseVerified(ctx context.Context, inst domain.Installation) string {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return "unknown (cannot read the release record)"
	}
	if current.IsZero() {
		return "unknown (no release is installed)"
	}
	var parts []string
	seen := map[domain.SignatureSuite]bool{}
	if c := current.SignatureVerified; c != nil {
		parts = append(parts, fmt.Sprintf("%s by %s when %s staged it", domain.SuiteMinisign, c.KeyID, c.OperationID))
		seen[domain.SuiteMinisign] = true
	}
	for _, key := range inst.Policy.SigningKeys {
		if k, err := domain.ParsePublicKey(key); err == nil && !seen[k.Suite] {
			seen[k.Suite] = true
			parts = append(parts, string(k.Suite)+" not recorded")
		}
	}
	if len(parts) == 0 {
		return "none recorded for the installed release"
	}
	return strings.Join(parts, ", ")
}

// authorityVerified is the applied document, which counts only when its key
// is the authority pinned now (SyncConfig.AuthorityFleetSchema's rule).
func authorityVerified(sync domain.SyncConfig) string {
	if len(sync.Authority) == 0 {
		return "none"
	}
	a := sync.Applied
	if a == nil || a.AuthorityKeyID != sync.Authority.KeyID() {
		return "no document by this key applied"
	}
	at, _ := a.At.MarshalText()
	return fmt.Sprintf("document %d by %s, applied %s", a.Serial, a.AuthorityKeyID, at)
}

// keyList is keys by suite and id; a key the domain's parser refuses is
// unknown, counted and never guessed.
func keyList(keys []string) string {
	if len(keys) == 0 {
		return "none"
	}
	named := make([]string, len(keys))
	for i, key := range keys {
		named[i] = "unknown"
		if k, err := domain.ParsePublicKey(key); err == nil {
			named[i] = string(k.Suite) + " " + k.ID()
		}
	}
	return fmt.Sprintf("%d %s: %s", len(keys), plural(len(keys), "key"), strings.Join(named, ", "))
}

func nonEmpty(keys ...string) []string {
	var out []string
	for _, key := range keys {
		if key != "" {
			out = append(out, key)
		}
	}
	return out
}

func plural(n int, noun string) string {
	if n == 1 {
		return noun
	}
	return noun + "s"
}
