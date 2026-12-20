package ops

import (
	"context"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Summary is one installation as the console's installations table draws it,
// read from its state alone: the installation, its release pointers, the
// update candidate and the journal. It never asks the runtime or the backup
// engine, so the console reads it for every installation on the machine while
// it polls only the selected one (RFC 0073 decision 6, RFC 0083 §5.3).
type Summary struct {
	Product        string `json:"product"`
	InstallationID string `json:"installation_id"`
	Profile        string `json:"profile,omitempty"`

	Current *domain.ReleaseRecord `json:"current_release,omitempty"`
	// Staged is a release fetched and verified, ready to install.
	Staged *domain.UpdateCandidate `json:"staged_release,omitempty"`

	Stopped *domain.Stop `json:"stopped,omitempty"`

	// LastOperation is the operation that ran last, Running one still
	// running, and LastBackup the newest backup the journal says succeeded.
	// Its size is the backup engine's to say, so it is not here.
	LastOperation  *domain.OperationRecord  `json:"last_operation,omitempty"`
	Running        *domain.OperationRecord  `json:"running,omitempty"`
	LastBackup     *domain.OperationRecord  `json:"last_backup,omitempty"`
	NeedsAttention []domain.OperationRecord `json:"needs_attention,omitempty"`

	// Problems are the reads that failed, each said once.
	Problems []string `json:"problems,omitempty"`
}

// Summarize reads one installation's summary. Like GetStatus, each part
// degrades on its own: a journal that cannot be read leaves the release shown.
func Summarize(ctx context.Context, d *Deps) (Summary, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Summary{}, err
	}
	out := Summary{
		Product:        inst.Product,
		InstallationID: inst.ID,
		Profile:        inst.ProfileSetting(),
		Stopped:        inst.Stopped,
	}
	if current, err := d.State.CurrentRelease(ctx); err != nil {
		out.Problems = append(out.Problems, "cannot read the current release: "+domain.AsError(err).Message)
	} else if !current.IsZero() {
		out.Current = &current
	}
	if candidate, err := d.State.UpdateCandidate(ctx); err != nil {
		out.Problems = append(out.Problems, "cannot read the update candidate: "+domain.AsError(err).Message)
	} else if candidate.IsStaged() {
		out.Staged = &candidate
	}

	lock := d.deploymentLock(ctx) // before the journal, as needingAttention asks
	recs, err := d.State.Operations(ctx, ports.Filter{LastRun: true})
	if err != nil {
		out.Problems = append(out.Problems, "cannot read the journal: "+domain.AsError(err).Message)
		return out, nil
	}
	// What `status` lists (#856): one a process that died left running is
	// held, not running.
	out.NeedsAttention = d.needingAttention(ctx, recs, lock)
	for i, rec := range recs {
		if i == 0 {
			out.LastOperation = &recs[i]
		}
		if rec.Status == domain.StatusRunning && out.Running == nil &&
			!slices.ContainsFunc(out.NeedsAttention, func(held domain.OperationRecord) bool { return held.ID == rec.ID }) {
			out.Running = &recs[i]
		}
		if out.LastBackup == nil && rec.Type == domain.OpTypeBackup && rec.Status == domain.StatusSucceeded && !rec.DryRun {
			out.LastBackup = &recs[i]
		}
	}
	return out, nil
}
