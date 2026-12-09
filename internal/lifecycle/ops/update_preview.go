package ops

import (
	"cmp"
	"context"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/release"
)

// UpdatePreview is what `update --dry-run` adds to the plan: what the update
// risks, beside what it would run.
type UpdatePreview struct {
	// Rollback is what returning to the release installed now would take
	// once the new one is installed. Nil on a first install, or when the
	// installed release cannot be read.
	Rollback *UpdateRollback `json:"rollback,omitempty"`

	// Images lists the images whose reference the update changes, adds or
	// removes, by name. Unchanged images are left out.
	Images []ImageChange `json:"image_changes,omitempty"`

	// Notes is the new release's notes, as the vendor wrote them.
	Notes string `json:"release_notes,omitempty"`

	// BootSteps lists the boot steps the update adds, drops or changes for
	// the installation's selection on this platform, by name. A step it
	// adds runs at the next boot (RFC 0075 decision 35).
	BootSteps []BootStepChange `json:"boot_steps,omitempty"`
}

// BootStepChange is one boot step an update adds, drops or changes, and the
// stage it runs at: the new release's, or the old one's for a step dropped.
type BootStepChange struct {
	Name   string           `json:"name"`
	Stage  domain.BootStage `json:"stage"`
	Change ChangeKind       `json:"change"`
}

// UpdateRollback is the rollback assessment run before the update, as the
// unattended gate runs it (domain.AssessUnattended).
type UpdateRollback struct {
	domain.RollbackAssessment

	To string `json:"to"`

	// SchemaChecked says whether the releases declare enough to compare the
	// database schema: the schema the new one's migrations produce, and the
	// highest the installed one reads. Without both, SchemaCompatible is
	// not a finding.
	SchemaChecked bool `json:"schema_checked"`

	// NoDatabase says the new release declares it keeps no database, so
	// there is no schema to check rather than one left unchecked.
	NoDatabase bool `json:"no_database,omitempty"`

	// DroppedParameters are the parameters the installed release requires
	// and the new one does not declare. The update retires their values,
	// `config set` takes no name the new release does not declare, and so
	// rollback's preflight refuses.
	DroppedParameters []string `json:"dropped_parameters,omitempty"`
}

// ImageChange is one image the update moves. From is empty for an image the
// new release adds, and To for one it drops.
type ImageChange struct {
	Name string `json:"name"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// previewUpdate reads the new release where it is now: a plan stages nothing,
// so the copy the store would hold is not there to read the notes from.
func previewUpdate(fallback *fallbackRelease, inst domain.Installation, running, next domain.Release) UpdatePreview {
	out := UpdatePreview{Notes: release.Notes(next)}
	if fallback == nil || !fallback.Known {
		return out
	}

	target := next.Manifest.EffectiveCompatibility(inst.RuntimeName())
	out.Rollback = &UpdateRollback{
		RollbackAssessment: domain.AssessRollback(target, fallback.Compatibility, target.DatabaseSchemaProduces),
		To:                 fallback.Version.String(),
		SchemaChecked:      target.DatabaseSchemaProduces > 0 && fallback.Compatibility.DatabaseSchemaMax > 0,
		NoDatabase:         target.Database == domain.DatabaseNone,
	}
	// What rollback's preflight will read: the values the update leaves.
	kept := withoutParameters(inst, domain.Parameters(inst.Parameters).ValidateAgainst(next.Manifest.Parameters))
	out.Rollback.DroppedParameters = domain.MissingRequired(running.Manifest.Parameters, kept.Parameters)

	before, after := running.Manifest.Images, next.Manifest.Images
	for name, img := range after {
		if was, ok := before[name]; !ok || was.Ref != img.Ref {
			out.Images = append(out.Images, ImageChange{Name: name, From: was.Ref, To: img.Ref})
		}
	}
	for name, img := range before {
		if _, ok := after[name]; !ok {
			out.Images = append(out.Images, ImageChange{Name: name, From: img.Ref})
		}
	}
	slices.SortFunc(out.Images, func(a, b ImageChange) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// bootStepChanges is what moving from one release to another does to the boot
// steps of the installation's selection on this platform, by name: each added,
// dropped, or declared differently, as `release diff` compares them. from is
// zero on a first install.
func (d *Deps) bootStepChanges(from, to domain.Release, inst domain.Installation) []BootStepChange {
	selected := func(rel domain.Release) (map[string]domain.BootStepSpec, map[string]string) {
		out := map[string]domain.BootStepSpec{}
		if len(rel.Manifest.Boot) == 0 {
			return out, nil
		}
		selection, err := d.readSelection(rel, inst, nil)
		if err != nil {
			return out, nil
		}
		for _, step := range rel.Manifest.BootStepsFor(selection, d.platform()) {
			out[step.Name] = step
		}
		return out, describeBootSteps(rel.Manifest.BootStepsFor(selection, d.platform()))
	}
	before, wasDescribed := selected(from)
	after, isDescribed := selected(to)
	var out []BootStepChange
	for name, step := range after {
		switch _, had := before[name]; {
		case !had:
			out = append(out, BootStepChange{Name: name, Stage: step.Stage, Change: ChangeAdded})
		case wasDescribed[name] != isDescribed[name]:
			out = append(out, BootStepChange{Name: name, Stage: step.Stage, Change: ChangeChanged})
		}
	}
	for name, step := range before {
		if _, kept := after[name]; !kept {
			out = append(out, BootStepChange{Name: name, Stage: step.Stage, Change: ChangeRemoved})
		}
	}
	slices.SortFunc(out, func(a, b BootStepChange) int { return cmp.Compare(a.Name, b.Name) })
	return out
}

// bootStepsNote is what an update's summary adds for the steps it installed:
// they run at the next boot, not now (RFC 0075 decisions 2 and 37). Only the
// ones whose unit is enabled: a machine that manages no units was told they are
// not installed, a reconciliation that failed warned, and a unit left on disk
// disabled stays so, which doctor says.
func (d *Deps) bootStepsNote(ctx context.Context, changes []BootStepChange) string {
	if d.Supervisor == nil {
		return ""
	}
	var added []string
	for _, c := range changes {
		if c.Change != ChangeAdded {
			continue
		}
		if state, err := d.Supervisor.Status(ctx, d.stepUnitName(c.Name)); err == nil && state.Enabled {
			added = append(added, c.Name+" ("+string(c.Stage)+")")
		}
	}
	switch len(added) {
	case 0:
		return ""
	case 1:
		return "; the boot step " + added[0] + " runs at the next boot"
	}
	return "; the boot steps " + domain.JoinAnd(added) + " run at the next boot"
}
