package state

import (
	"context"
	crand "crypto/rand"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
	"github.com/morzecrew/morzer/internal/ports"
)

// What a trim drops is archived, not lost (#720): a listing with the archive
// reads every operation the journal held before, the archived ones without
// their steps, and one asked for by id is given whole.
func TestATrimArchivesWhatItDrops(t *testing.T) {
	for seed := range uint64(100) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := mrand(seed)
			paths := domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, engineJournal(rng, 10+rng.IntN(60)))
			before, _ := reads(t, paths)

			dropped, err := New(paths).trim(1 + rng.IntN(5))
			require.NoError(t, err)

			hot, _ := reads(t, paths)
			all := archivedReads(t, paths)
			require.Len(t, all, len(before))
			require.Len(t, hot, len(before)-dropped)
			inHot := map[string]bool{}
			for _, rec := range hot {
				inHot[rec.ID] = true
			}
			want := map[string]domain.OperationRecord{}
			for _, rec := range before {
				want[rec.ID] = rec
			}
			for i, rec := range all {
				if i > 0 {
					require.False(t, rec.StartedAt.After(all[i-1].StartedAt.Time), "newest first")
				}
				whole := want[rec.ID]
				if inHot[rec.ID] {
					require.Equal(t, whole, rec)
					continue
				}
				stepless := whole
				stepless.Steps = nil
				require.Equal(t, stepless, rec)
				one, err := New(paths).Operations(context.Background(), ports.Filter{ID: rec.ID, Archived: true})
				require.NoError(t, err)
				require.Equal(t, []domain.OperationRecord{whole}, one)
			}
		})
	}
}

// A trim stopped between its archive and its rename leaves a record in both,
// which a reader of both reads once, from the journal.
func TestARecordInTheJournalAndItsArchiveIsReadOnce(t *testing.T) {
	rng := mrand(720)
	paths := domain.PathsUnder(t.TempDir(), "demo")
	writeJournal(t, paths, engineJournal(rng, 40))
	before, _ := reads(t, paths)

	s := New(paths)
	f, err := lockJournal(paths.JournalFile(), os.O_RDONLY)
	require.NoError(t, err)
	read, err := readLocked(f)
	require.NoError(t, err)
	kept, dropped := keptOperations(read.records, read.last, 1)
	require.Positive(t, dropped)
	require.NoError(t, s.archive(f, read, kept))
	require.NoError(t, s.archive(f, read, kept)) // and a second trim stopped there too
	require.NoError(t, f.Close())

	require.Equal(t, before, archivedReads(t, paths))
}

// A copy of a record that does not decode, though its id reads, does not hide
// a later copy that does.
func TestADamagedArchivedCopyDoesNotHideAWholeOne(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	require.NoError(t, os.MkdirAll(paths.ManagerDir(), 0o755))
	whole := domain.OperationRecord{SchemaVersion: 1, ID: "op_archived", Type: domain.OpTypeTask, Status: domain.StatusSucceeded}
	line, err := json.Marshal(whole)
	require.NoError(t, err)
	segment := coldlog.Name(paths.JournalArchive(), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC))
	for _, l := range [][]byte{line[:len(line)/2], line} {
		e, err := coldlog.NewEntry()
		require.NoError(t, err)
		require.NoError(t, e.Add(l))
		require.NoError(t, e.Commit(segment, 0o640))
	}

	listed := archivedReads(t, paths)
	require.Len(t, listed, 1)
	assert.Equal(t, "op_archived", listed[0].ID)
	one, err := New(paths).Operations(context.Background(), ports.Filter{ID: "op_archived", Archived: true})
	require.NoError(t, err)
	assert.Len(t, one, 1)
}

// An archived operation goes to the segment of the month its id was minted
// in, and is found there by its id alone.
func TestAnArchivedOperationIsFoundInItsMonth(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	var ids []string
	for _, at := range []time.Time{
		time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC),
		time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC),
		time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	} {
		id := "op_" + ulid.MustNew(ulid.Timestamp(at), crand.Reader).String()
		ids = append(ids, id)
		appendFactsRun(t, s, id, 2)
	}
	dropped, err := New(paths).trim(1)
	require.NoError(t, err)
	require.Equal(t, 2, dropped)

	segments, err := coldlog.Segments(paths.JournalArchive())
	require.NoError(t, err)
	require.Equal(t, []string{
		coldlog.Name(paths.JournalArchive(), time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)),
		coldlog.Name(paths.JournalArchive(), time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)),
	}, segments)

	// November's segment alone answers for its operation.
	require.NoError(t, os.Remove(segments[1]))
	one, err := New(paths).Operations(context.Background(), ports.Filter{ID: ids[0], Archived: true})
	require.NoError(t, err)
	require.Len(t, one, 1)
	require.Len(t, one[0].Steps, 2)
	gone, err := New(paths).Operations(context.Background(), ports.Filter{ID: ids[1], Archived: true})
	require.NoError(t, err)
	require.Empty(t, gone)
	// And without Archived, the journal alone.
	none, err := New(paths).Operations(context.Background(), ports.Filter{ID: ids[0]})
	require.NoError(t, err)
	require.Empty(t, none)
}

// Completion reads the archive only once what is typed pins the month an id
// was minted in, and only that month's segment (#720).
func TestAPrefixReadsTheArchiveOnlyOnceItPinsItsMonth(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	var ids []string
	for _, at := range []time.Time{
		time.Date(2026, 11, 30, 23, 59, 0, 0, time.UTC),
		time.Date(2026, 12, 1, 0, 1, 0, 0, time.UTC),
		time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC),
	} {
		id := "op_" + ulid.MustNew(ulid.Timestamp(at), crand.Reader).String()
		ids = append(ids, id)
		appendFactsRun(t, s, id, 2)
	}
	_, err := New(paths).trim(1)
	require.NoError(t, err)
	read := func(prefix string) []string {
		t.Helper()
		recs, err := New(paths).Operations(context.Background(), ports.Filter{IDPrefix: prefix, Archived: true})
		require.NoError(t, err)
		var got []string
		for _, rec := range recs {
			got = append(got, rec.ID)
		}
		return got
	}

	// Three characters leave a year open: the journal alone.
	assert.Equal(t, []string{ids[2]}, read(ids[0][:6]))
	// Four pin it to two months at most, and both archived runs are in them.
	assert.ElementsMatch(t, ids, read(ids[0][:7]))
	// The whole id, its own month's segment only.
	assert.Equal(t, []string{ids[0]}, read(ids[0]))
	december, _ := coldlog.Segments(paths.JournalArchive())
	require.NoError(t, os.Remove(december[1]))
	assert.Empty(t, read(ids[1]))
}

func TestMintedMonths(t *testing.T) {
	id := "op_" + ulid.MustNew(ulid.Timestamp(time.Date(2026, 12, 12, 20, 0, 0, 0, time.UTC)), crand.Reader).String()
	for _, tc := range []struct{ name, prefix string }{
		{"empty", ""},
		{"no time", "op_"},
		{"a year open", id[:6]},
		{"past the largest time", "op_8"},
		{"not Crockford", "op_0U"},
		{"not an operation", "inst_01K"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := mintedMonths(tc.prefix)
			assert.False(t, ok, "%q", tc.prefix)
		})
	}
	months, ok := mintedMonths(id[:7])
	require.True(t, ok)
	assert.LessOrEqual(t, len(months), maxPrefixMonths)
	assert.Contains(t, months, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	months, ok = mintedMonths(id)
	require.True(t, ok)
	assert.Equal(t, []time.Time{time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}, months)
}

// A segment that cannot be written leaves the journal as it was.
func TestATrimThatCannotArchiveLeavesTheJournal(t *testing.T) {
	rng := mrand(7200)
	paths := domain.PathsUnder(t.TempDir(), "demo")
	writeJournal(t, paths, engineJournal(rng, 40))
	data := readFile(t, paths.JournalFile())
	// A directory where the month's segment goes.
	require.NoError(t, os.MkdirAll(coldlog.Name(paths.JournalArchive(), time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)), 0o750))

	_, err := New(paths).trim(1)
	require.Error(t, err)
	require.Equal(t, data, readFile(t, paths.JournalFile()))
}

func archivedReads(t *testing.T, paths domain.Paths) []domain.OperationRecord {
	t.Helper()
	all, err := New(paths).Operations(context.Background(), ports.Filter{Archived: true})
	require.NoError(t, err)
	return all
}

func mrand(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 720)) }
