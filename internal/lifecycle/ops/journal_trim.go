package ops

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

// journalTrimmer is the store's half of keeping the journal bounded (#719).
// Asked for rather than required: a store without it trims nothing.
type journalTrimmer interface {
	TrimJournal(ctx context.Context, keepFacts int) (int, error)
}

// trimJournal compacts the journal and drops the finished facts runs past
// retention.operations, once an operation is done with the deployment lock and
// before it lets it go, then removes the archive's months past
// retention.operations_archive. Best effort: a trim that fails warns, and what
// the operation did stands. An installation that cannot be read, as after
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
	if months := inst.Policy.RetainOperationsArchive; months > 0 {
		if err := pruneArchive(d.Paths.JournalArchive(), d.now(), months); err != nil {
			d.warnf("cannot remove the operation journal's archive past %d month(s): %s", months, err)
		}
	}
}

// pruneArchive removes base's segments of months more than months before the
// one now falls in, in UTC, so at least that many whole months stay (#720).
// Each segment's age is counted in months rather than months taken from now,
// which a count past any calendar would wrap into a date after every
// segment (#746).
func pruneArchive(base string, now time.Time, months int) error {
	now = now.UTC()
	segments, err := coldlog.Segments(base)
	if err != nil {
		return err
	}
	for _, path := range segments {
		month, ok := coldlog.Month(path)
		if ok && (now.Year()-month.Year())*12+int(now.Month())-int(month.Month()) > months {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}
