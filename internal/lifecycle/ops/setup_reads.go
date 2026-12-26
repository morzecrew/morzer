package ops

import (
	"context"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/release"
)

// The reads the console's setup screen makes while the operator answers
// (spec 0083 §5.6). Each only reads: what writes is the reviewed command the
// console hands the terminal to.

// InitToolChecks runs the tool checks init runs first, for these answers: the
// chosen runtime's tools and sops, by the ids init gives them (p4#3). The sops
// probe and the disk refusal run only in init itself. Nothing is published.
func InitToolChecks(ctx context.Context, d *Deps, opts InitOptions) []events.CheckResult {
	opts.Repair = false // a repair reads the installation; setup makes a new one
	return preflight.NewRunner(nil).Run(ctx, d.initToolChecks(ctx, opts)).Results
}

// RuntimeFound is a runtime this manager drives, and whether this machine has
// what it needs: Problem is the first of its tool checks that did not pass.
type RuntimeFound struct {
	Name    string
	Found   bool
	Problem string
}

// RuntimesFound is every runtime this manager drives, each held to its tools
// as init holds the one it is given.
func RuntimesFound(ctx context.Context, d *Deps) []RuntimeFound {
	var out []RuntimeFound
	for _, r := range d.EveryRuntime() {
		f := RuntimeFound{Name: r.Name(), Found: true}
		checks := d.runtimeToolChecksFor(r)
		results := preflight.NewRunner(nil).Run(ctx, checks).Results
		if len(results) < len(checks) {
			// The read was cut short before its checks ran.
			f.Found, f.Problem = false, "not checked: "+context.Cause(ctx).Error()
			out = append(out, f)
			continue
		}
		for _, res := range results {
			if res.Status == events.CheckFail {
				f.Found, f.Problem = false, res.Message
				break
			}
			if res.Status != events.CheckOK && f.Problem == "" {
				f.Problem = res.Message // found, below a floor: a warning
			}
		}
		out = append(out, f)
	}
	return out
}

// UnsetSecrets names the secrets the installation's release requires that have
// no value, names only (p4#4): what init leaves for `secret set`. None where
// no release is recorded. It reads the manifest as facts does, unhashed: the
// cached resolve writes its digest, and the console's reads write nothing.
func UnsetSecrets(ctx context.Context, d *Deps) ([]string, error) {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return nil, err
	}
	root, err := d.currentReleaseRoot(current)
	if err != nil {
		return nil, err
	}
	manifest, err := release.LoadManifest(filepath.Join(root, release.ManifestFileName))
	if err != nil {
		return nil, err
	}
	schema, err := release.LoadSecretSchema(domain.Release{Root: root, Manifest: manifest})
	if err != nil || len(schema.Secrets) == 0 {
		return nil, err
	}
	// Metadata, not Load: names and lengths, and no value reaches the
	// console's code (decision 3).
	meta, err := d.Secrets.Metadata(ctx)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(meta))
	for _, m := range meta {
		set[m.Name] = m.Length > 0
	}
	var unset []string
	for _, s := range schema.Secrets {
		if s.Required && !set[s.Name] {
			unset = append(unset, s.Name)
		}
	}
	slices.Sort(unset)
	return unset, nil
}
