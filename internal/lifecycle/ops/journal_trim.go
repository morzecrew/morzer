package ops

import (
	"context"

	"github.com/morzecrew/morzer/internal/domain"
)

// journalTrimmer is the store's half of keeping the journal bounded (#719).
// Asked for rather than required: a store without it trims nothing.
type journalTrimmer interface {
	TrimJournal(ctx context.Context, keepFacts int) (int, error)
}

// trimJournal compacts the journal and drops the finished facts runs past
// retention.operations, once an operation is done with the deployment lock and
// before it lets it go. Best effort: a trim that fails warns, and what the
// operation did stands. An installation that cannot be read, as after
// `remove`, is not trimmed.
func (d *Deps) trimJournal(ctx context.Context) {
	t, ok := d.State.(journalTrimmer)
	if !ok {
		return
	}
	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return
	}
	if _, err := t.TrimJournal(ctx, inst.RetentionOperations()); err != nil {
		d.warnf("cannot trim the operation journal: %s", domain.AsError(err).Message)
	}
}
