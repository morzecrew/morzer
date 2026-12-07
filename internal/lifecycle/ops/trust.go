package ops

import (
	"context"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// The keys a release signature is checked against change here after `init`
// (RFC 0004 decision 24). Not through `config set`: the policy is a list, and a
// rotation is two steps -- trust the new key, install a release it signed, stop
// trusting the old one -- which a single assignment cannot express.
//
// Like a setting, a change converges nothing, so it takes the deployment lock
// and writes the state, and is not an engine operation.

// TrustReport is the release signing keys this installation accepts.
type TrustReport struct {
	RequireSignature bool     `json:"require_signature"`
	Keys             []string `json:"keys"`
}

// TrustList reads the trusted keys. Read-only: no lock.
func TrustList(ctx context.Context, d *Deps) (TrustReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return TrustReport{}, err
	}
	return TrustReport{
		RequireSignature: inst.Policy.RequireSignature,
		Keys:             append([]string{}, inst.Policy.SigningKeys...),
	}, nil
}

// TrustAdd trusts release signatures made with key.
//
// Adding a key already trusted is a no-op that says so rather than an error: a
// rotation is a procedure an operator re-runs, and the re-run should not fail
// at the step that already worked.
//
// Each decision is made once, under the lock against a fresh read. withLock
// takes no lock for a plan, so a plan reaches the same check a real run does
// rather than a copy of it made before the lock.
func TrustAdd(ctx context.Context, d *Deps, opts Options, key string) (Result, error) {
	key = canonicalKey(key)
	if err := d.checkSigningKeys([]string{key}); err != nil {
		return Result{}, err
	}

	added := false
	err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts, func(ctx context.Context) error {
		current, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(current.Policy.SigningKeys, sameKey(key)) {
			return nil
		}
		added = true
		if opts.DryRun {
			return nil
		}
		current.Policy.SigningKeys = append(current.Policy.SigningKeys, key)
		return d.saveInstallation(ctx, current)
	})
	switch {
	case err != nil:
		return Result{}, err
	case !added:
		return Result{Summary: "release signatures by " + keyLabel(key) + " are already trusted"}, nil
	case opts.DryRun:
		return Result{Summary: "would trust release signatures by " + keyLabel(key)}, nil
	}
	return Result{Summary: "release signatures by " + keyLabel(key) + " are now trusted"}, nil
}

// TrustRemove stops trusting release signatures made with key.
//
// Refused, in a plan as in a run, when it would leave a policy nothing can
// satisfy: a machine requiring a signature with no key to check one against
// refuses every release, and unattended updates require exactly that policy.
func TrustRemove(ctx context.Context, d *Deps, opts Options, key string) (Result, error) {
	key = canonicalKey(key)
	err := d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts, func(ctx context.Context) error {
		current, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		remaining, err := untrust(current, key)
		if err != nil || opts.DryRun {
			return err
		}
		current.Policy.SigningKeys = remaining
		return d.saveInstallation(ctx, current)
	})
	switch {
	case err != nil:
		return Result{}, err
	case opts.DryRun:
		return Result{Summary: "would stop trusting release signatures by " + keyLabel(key)}, nil
	}
	return Result{Summary: "release signatures by " + keyLabel(key) + " are no longer trusted"}, nil
}

// untrust returns the keys that remain once key is removed, or why it cannot be.
func untrust(inst domain.Installation, key string) ([]string, error) {
	trusted := inst.Policy.SigningKeys
	if !slices.ContainsFunc(trusted, sameKey(key)) {
		e := domain.Usage("%s is not a trusted signing key", key)
		if len(trusted) == 0 {
			return nil, e.WithHint("this installation trusts no signing key")
		}
		return nil, e.WithHint("the trusted keys are: %s", strings.Join(trusted, ", "))
	}
	remaining := slices.DeleteFunc(slices.Clone(trusted), sameKey(key))
	if inst.Policy.RequireSignature && !domain.HasMinisignKey(remaining) {
		hint := "trust the replacement first with `morzer release trust add <key>`"
		if inst.Update.AutoApply {
			hint += "; update.auto_apply needs a required signature too"
		}
		// A required signature is a minisign one until RFC 0078's P4:
		// an ML-DSA key left behind could satisfy none (D3).
		only := "the only trusted key"
		if len(remaining) > 0 {
			only = "the only trusted minisign key"
		}
		return nil, domain.ValidationError(nil,
			"%s is %s, and this installation requires a signature, "+
				"so no release could be installed without it", keyLabel(key), only).WithHint("%s", hint)
	}
	return remaining, nil
}

// sameKey matches a stored key as the verifier reads it: trimmed, and one key
// whichever way it is written, so a minisign key given with its suite matches
// the bare line stored. `init` kept keys as typed until it trimmed them, so an
// installation can hold one with the whitespace it was typed with, and an
// exact match would neither find it to remove nor notice that adding it again
// adds nothing.
func sameKey(key string) func(string) bool {
	want, err := domain.ParsePublicKey(key)
	return func(stored string) bool {
		if got, gotErr := domain.ParsePublicKey(stored); err == nil && gotErr == nil {
			return got.Equal(want)
		}
		return strings.TrimSpace(stored) == strings.TrimSpace(key)
	}
}

// canonicalKey is a key as it is stored: trimmed, and in its canonical text
// when it parses, which writes a minisign key bare so a manager from before
// typed keys reads every line it could before (RFC 0078 D3).
func canonicalKey(key string) string {
	if parsed, err := domain.ParsePublicKey(key); err == nil {
		return parsed.String()
	}
	return strings.TrimSpace(key)
}

// keyLabel names a key in a message: a minisign key by its line, as always,
// and any other by its suite and id rather than kilobytes of base64.
func keyLabel(key string) string {
	if parsed, err := domain.ParsePublicKey(key); err == nil && parsed.Suite != domain.SuiteMinisign {
		return string(parsed.Suite) + " key " + parsed.ID()
	}
	return key
}

// checkSigningKeys asks the verifier whether each key is one it could check a
// signature against. A verifier that cannot judge keys accepts them, which is
// what every key met before one could.
func (d *Deps) checkSigningKeys(keys []string) error {
	kc, ok := d.Verifier.(ports.KeyChecker)
	if !ok {
		return nil
	}
	for _, key := range keys {
		if err := kc.CheckKey(key); err != nil {
			return err
		}
	}
	return nil
}
