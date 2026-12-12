package ops

import (
	"context"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// History is the operation journal as `morzer history` reports it: the last
// record of each operation, newest first.
type History struct {
	Operations []domain.OperationRecord `json:"operations"`

	// Total is how many operations the journal holds, so a listing cut at a
	// limit says how much it left out. A listing of them all counts the
	// archive's too.
	Total int `json:"total"`
}

// ListHistory reads the journal, keeping the newest limit operations, or all
// of them when limit is zero, with those a trim archived (#720), each without
// its steps.
func ListHistory(ctx context.Context, d *Deps, limit int) (History, error) {
	recs, err := d.State.Operations(ctx, ports.Filter{Archived: limit == 0})
	if err != nil {
		return History{}, err
	}
	out := History{Operations: recs, Total: len(recs)}
	if limit > 0 && len(recs) > limit {
		out.Operations = recs[:limit]
	}
	return out, nil
}

// ShowOperation reads one operation's record, from the journal or its archive.
func ShowOperation(ctx context.Context, d *Deps, id string) (domain.OperationRecord, error) {
	recs, err := d.State.Operations(ctx, ports.Filter{ID: id, Archived: true})
	if err != nil {
		return domain.OperationRecord{}, err
	}
	if len(recs) == 0 {
		return domain.OperationRecord{}, domain.ValidationError(domain.ErrNotFound, "no operation with id %q", id).
			WithHint("run `morzer history` to see the operations this installation recorded")
	}
	return recs[0], nil
}
