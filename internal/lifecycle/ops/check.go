package ops

import (
	"context"
	"errors"
	"fmt"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// UpdateCheckOptions are the inputs to an update check.
type UpdateCheckOptions struct {
	Options

	// Ref is where to look. Empty uses the ref recorded with the current
	// release, which is why `init` and `update` record one, and failing
	// that the configured channel.
	Ref string

	// Explicit marks a check an operator asked for by name, which is its
	// own authorisation. Unprompted callers -- `doctor`, `status` -- leave
	// it false and are gated by `update.check`.
	Explicit bool
}

// UpdateCheckResult is what a check found.
type UpdateCheckResult struct {
	// Ref is where it looked.
	Ref string `json:"ref,omitempty"`

	// FollowsChannel says the installation has an update channel, wherever this
	// looked: with none, nothing newer found is not being up to date.
	FollowsChannel bool `json:"follows_channel"`

	// Installed is what is running now.
	Installed domain.Version `json:"installed"`

	// Latest is the newest version the source offers that this
	// installation could actually move to. Zero when there is none.
	Latest domain.Version `json:"latest,omitempty"`

	// Available is true when Latest is newer than Installed.
	Available bool `json:"available"`

	// Considered is how many versions the source offered, before
	// compatibility narrowed them.
	Considered int `json:"considered"`
}

// CheckForUpdate asks a release source what versions exist.
//
// It exists because ReleaseSource.List has been implemented against the OCI tag
// list since RFC 0004, carries a comment saying it is on the port for exactly
// this, and has never been called by anything.
//
// Every refusal here is a refusal to *guess*. A transport that cannot
// enumerate, an installation with no recorded ref, a check that is not
// permitted: each says so, because reporting "up to date" for a question that
// was never asked is the worst outcome this feature has.
func CheckForUpdate(ctx context.Context, d *Deps, opts UpdateCheckOptions) (UpdateCheckResult, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	if !inst.Update.CheckAllowed(opts.Explicit) {
		return UpdateCheckResult{}, domain.ValidationError(domain.ErrUnsupported,
			"update checking is not enabled on this installation").
			WithHint("a check contacts the vendor's registry; enable it with " +
				"`morzer config set update.check=true`, or ask for one now with " +
				"`morzer update --check`")
	}

	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	if current.IsZero() {
		return UpdateCheckResult{}, domain.ValidationError(domain.ErrReleaseNotFound,
			"no release is installed, so there is nothing to compare against")
	}

	ref := opts.Ref
	if ref == "" {
		ref = current.SourceRef
	}
	// The channel's repository, when nothing was recorded: the operator
	// has said where releases come from, and enumerating it ignores the
	// tag. Second to the recorded ref, which is where the running release
	// actually came from (RFC 0016 decision 15).
	if ref == "" {
		ref = inst.Update.Channel
	}
	if ref == "" {
		return UpdateCheckResult{}, domain.ValidationError(domain.ErrNotFound,
			"this installation has no recorded release source").
			WithHint("pass one -- `morzer update --check <ref>` -- set " +
				"`update.channel`, or install the next release from a ref, which records it")
	}

	parsed, err := ports.ParseRef(ref)
	if err != nil {
		return UpdateCheckResult{}, err
	}
	if d.Source == nil {
		return UpdateCheckResult{}, domain.Internal(nil, "no release source is configured")
	}

	versions, err := d.Source.List(ctx, parsed)
	// A recorded source that cannot list -- a local bundle, one file over
	// HTTPS -- says where the running release came from, not where the next
	// one is, and `init` and `update` both record a local path. The channel
	// says that, when one is set. A ref the operator passed is not replaced.
	if errors.Is(err, domain.ErrUnsupported) && opts.Ref == "" &&
		inst.Update.Channel != "" && ref != inst.Update.Channel {
		ref = inst.Update.Channel
		if parsed, err = ports.ParseRef(ref); err != nil {
			return UpdateCheckResult{}, err
		}
		versions, err = d.Source.List(ctx, parsed)
	}
	if err != nil {
		// Reported rather than swallowed. "This transport cannot
		// enumerate versions" is a true answer; "up to date" would be a
		// false one, and it is the false one an operator would act on.
		//
		// Said in terms of where the ref came from, because that is what
		// the operator changes: "file cannot list available versions" was
		// true and told them nothing to do.
		if errors.Is(err, domain.ErrUnsupported) {
			const channel = "`morzer config set update.channel=oci://<registry>/<repository>:<tag>`"
			switch {
			case opts.Ref != "":
				return UpdateCheckResult{}, domain.ValidationError(domain.ErrUnsupported,
					"a %s reference cannot list available versions", parsed.Scheme).
					WithHint("pass an oci:// reference; only an OCI registry keeps a tag list")
			case ref == inst.Update.Channel:
				return UpdateCheckResult{}, domain.ValidationError(domain.ErrUnsupported,
					"the update channel is a %s reference, which cannot list available versions",
					parsed.Scheme).
					WithHint("only an OCI registry keeps a tag list: %s", channel)
			default:
				return UpdateCheckResult{}, domain.ValidationError(domain.ErrUnsupported,
					"the installed release came from a %s reference, which cannot list "+
						"available versions", parsed.Scheme).
					WithHint("set the channel releases are published to, %s, or pass "+
						"one: `morzer update --check <ref>`", channel)
			}
		}
		return UpdateCheckResult{}, err
	}

	result := UpdateCheckResult{
		FollowsChannel: inst.Update.Channel != "",

		Ref:        ref,
		Installed:  current.Version,
		Considered: len(versions),
	}

	// Narrowed by what this installation could actually install, not by
	// what exists: telling an operator about a release their current one
	// cannot be upgraded from is telling them about work they cannot do.
	for _, v := range versions {
		if !v.GreaterThan(current.Version) {
			continue
		}
		// Prereleases are for the sandbox that asked for them. RFC 0014
		// gives every development build a prerelease version, so a
		// production machine offered them would be told about its
		// vendor's commits -- and a check whose answer is "1.4.1-dev.7 is
		// available" trains an operator to ignore the check.
		if v.Prerelease() != "" && !inst.IsDev() {
			continue
		}
		rep := domain.CheckUpgrade(current.Version, v, releaseCompatibility(d, inst.RuntimeName(), v),
			d.ManagerVersion, current.SchemaAtInstall)
		if !rep.OK {
			continue
		}
		if result.Latest.IsZero() || v.GreaterThan(result.Latest) {
			result.Latest = v
		}
	}
	result.Available = !result.Latest.IsZero()
	return result, nil
}

// releaseCompatibility returns what a candidate version declares for an
// installation on runtime, when it happens to be in the release store already.
//
// A version the source merely *lists* has not been fetched, so its manifest is
// not on this machine and its compatibility is unknown. The zero value admits
// it — which is the right direction for a report: `--check` tells an operator
// something exists, and `update` is what refuses. Narrowing here on absent
// information would hide a release rather than describe it.
func releaseCompatibility(d *Deps, runtime string, v domain.Version) domain.Compatibility {
	if rel, err := d.resolveInstalled(v.String()); err == nil {
		return rel.Manifest.EffectiveCompatibility(runtime)
	}
	return domain.Compatibility{}
}

// Summary renders the result for a human.
//
// The two outcomes are worded so they cannot be confused by a reader skimming,
// or by a script grepping. "X is available" and "X is the newest available"
// differ by three words and mean opposite things, which was the first draft.
func (r UpdateCheckResult) Summary() string {
	if r.Available {
		return fmt.Sprintf("%s is available (installed %s)", r.Latest, r.Installed)
	}
	return fmt.Sprintf("%s is installed; nothing newer is offered", r.Installed)
}
