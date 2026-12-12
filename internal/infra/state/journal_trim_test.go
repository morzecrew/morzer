package state

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A trim keeps every operation reading as it did, in the default order and in
// the order operations last ran, whatever crashes and other writers left in
// the journal: torn appends, lines that are not records, ties on the start
// second, operations that interleaved.
func TestATrimReadsAsBefore(t *testing.T) {
	for seed := range uint64(300) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 719))
			data := randomJournal(rng, seed%30 == 0)
			if seed%2 == 1 {
				data = engineJournal(rng, 5+rng.IntN(40))
			}
			paths := domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, data)
			before, beforeLast := reads(t, paths)

			_, err := New(paths).trim(len(before) + 1)
			require.NoError(t, err)

			after, afterLast := reads(t, paths)
			require.Equal(t, before, after)
			require.Equal(t, beforeLast, afterLast)
			// Every line now a record, most of them one an operation.
			lines := bytes.Count(readFile(t, paths.JournalFile()), []byte("\n"))
			require.LessOrEqual(t, lines, 2*len(after))
		})
	}
}

// A trim drops the finished facts runs past the newest it keeps, by the line
// each was last written on, and nothing else: no operation that is not a facts
// run, and no facts run unfinished or needing attention. What it keeps reads
// as it did.
func TestATrimDropsOnlyTheOldestFinishedFactsRuns(t *testing.T) {
	for seed := range uint64(200) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 7190))
			paths := domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, engineJournal(rng, 10+rng.IntN(60)))
			before, beforeLast := reads(t, paths)
			keep := 1 + rng.IntN(10)

			dropped, err := New(paths).trim(keep)
			require.NoError(t, err)

			after, afterLast := reads(t, paths)
			kept := map[string]bool{}
			for _, rec := range after {
				kept[rec.ID] = true
			}
			require.Equal(t, filtered(before, kept), after)
			require.Equal(t, filtered(beforeLast, kept), afterLast)

			var factsBefore, factsAfter int
			droppedSeen := false
			for _, rec := range beforeLast { // newest last run first
				if !rec.FinishedFactsRun() {
					require.True(t, kept[rec.ID], "%s is not a finished facts run", rec.ID)
					continue
				}
				factsBefore++
				if kept[rec.ID] {
					factsAfter++
					require.False(t, droppedSeen, "%s was kept past a newer one dropped", rec.ID)
				} else {
					droppedSeen = true
				}
			}
			require.Equal(t, min(factsBefore, keep), factsAfter)
			require.Equal(t, factsBefore-factsAfter, dropped)
		})
	}
}

// An operation whose final record lost its steps to the line limit keeps the
// last record that had them, in the file, and is still read as truncated.
func TestATruncatedOperationKeepsItsStepsInTheFile(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	ctx := context.Background()
	rec := domain.OperationRecord{ID: "op_big", Type: domain.OpTypeApply, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()), ManagerVersion: "0.25.0"}
	rec.Steps = []domain.StepRecord{{ID: "render", Status: domain.StepSucceeded}}
	require.NoError(t, s.AppendOperation(ctx, rec))
	rec.Steps = append(rec.Steps, domain.StepRecord{ID: "up", Status: domain.StepSucceeded})
	require.NoError(t, s.AppendOperation(ctx, rec))
	rec.Status = domain.StatusSucceeded
	rec.Steps[1].Message = strings.Repeat("x", maxJournalLine)
	require.NoError(t, s.AppendOperation(ctx, rec)) // truncated
	before, _ := reads(t, paths)
	require.Empty(t, before[0].Steps)

	_, err := New(paths).trim(1)
	require.NoError(t, err)

	after, _ := reads(t, paths)
	require.Equal(t, before, after)
	lines := strings.Split(strings.TrimSpace(string(readFile(t, paths.JournalFile()))), "\n")
	require.Len(t, lines, 2)
	var withSteps domain.OperationRecord
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &withSteps))
	require.Len(t, withSteps.Steps, 2)
}

// The trim's trigger: a tenth more finished facts runs than it keeps, or more
// than three lines an operation. Short of both, the file is not touched.
func TestATrimWaitsForItsTrigger(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	for i := range 11 {
		appendFactsRun(t, s, fmt.Sprintf("op_%02d", i), 1)
	}
	held, err := os.Stat(paths.JournalFile())
	require.NoError(t, err)

	dropped, err := s.TrimJournal(ctx, 10) // 11 is not more than 11
	require.NoError(t, err)
	require.Zero(t, dropped)
	now, err := os.Stat(paths.JournalFile())
	require.NoError(t, err)
	require.True(t, os.SameFile(held, now))

	appendFactsRun(t, s, "op_11", 1)
	dropped, err = s.TrimJournal(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 2, dropped)
	recs, err := s.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	require.Len(t, recs, 10)

	// A count past what eleven tenths of it can hold keeps them all.
	dropped, err = s.TrimJournal(ctx, math.MaxInt/11+1)
	require.NoError(t, err)
	require.Zero(t, dropped)
	held, err = os.Stat(paths.JournalFile())
	require.NoError(t, err)
	_, err = s.TrimJournal(ctx, math.MaxInt/11+1)
	require.NoError(t, err)
	now, err = os.Stat(paths.JournalFile())
	require.NoError(t, err)
	require.True(t, os.SameFile(held, now), "a journal short of its trigger was rewritten")

	// Four lines for one operation: compacted, nothing dropped.
	paths = domain.PathsUnder(t.TempDir(), "demo")
	s = New(paths)
	appendFactsRun(t, s, "op_00", 4)
	dropped, err = s.TrimJournal(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, dropped)
	require.Equal(t, 1, bytes.Count(readFile(t, paths.JournalFile()), []byte("\n")))
}

// A journal that cannot be read is an error, so the operation warns, and not a
// journal short of its trigger.
func TestATrimSaysWhenItCannotReadTheJournal(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	require.NoError(t, os.MkdirAll(filepath.Dir(paths.JournalFile()), 0o750))
	// A link to itself, which no one opens, root included.
	require.NoError(t, os.Symlink(paths.JournalFile(), paths.JournalFile()))
	_, err := New(paths).TrimJournal(context.Background(), 10)
	require.Error(t, err)
}

// A read that fails part way is not the whole journal, so no trim replaces the
// journal with what it read before the failure.
func TestATrimRefusesAJournalItCouldNotReadToTheEnd(t *testing.T) {
	// A directory opens and then fails every read, past the size it states.
	f, err := os.Open(t.TempDir())
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	_, err = readLocked(f)
	require.Error(t, err)
}

// A trim killed between writing its file and renaming it leaves the journal
// as it was and a file beside it nothing reads, which the next trim removes.
func TestATrimKilledBeforeItsRename(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	for i := range 4 {
		appendFactsRun(t, s, fmt.Sprintf("op_%02d", i), 3)
	}
	before, beforeLast := reads(t, paths)
	journal := readFile(t, paths.JournalFile())
	left := filepath.Join(filepath.Dir(paths.JournalFile()), trimPrefix(paths.JournalFile())+"123")
	require.NoError(t, os.WriteFile(left, journal[:len(journal)/2], 0o640))

	after, afterLast := reads(t, paths)
	require.Equal(t, before, after)
	require.Equal(t, beforeLast, afterLast)
	appendFactsRun(t, s, "op_04", 1)

	dropped, err := s.TrimJournal(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, 3, dropped)
	require.NoFileExists(t, left)
	recs, err := s.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	require.Equal(t, []string{"op_04", "op_03"}, ids(recs))
}

// An append racing a trim is never lost: `exec` appends without the deployment
// lock, and the trim holds the journal's lock while it reads and replaces the
// file, so an append waits for it and then writes to the file now there.
func TestAnAppendRacingATrimIsKept(t *testing.T) {
	ctx := context.Background()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	trimmer := New(paths)
	for i := range 4 {
		appendFactsRun(t, trimmer, fmt.Sprintf("op_%02d", i), 3)
	}

	// An `exec` opens the journal after the trim has read it and before it
	// renames its own into place, so the file it opened is the one replaced.
	appended := make(chan error, 1)
	beforeTrimRename = func() {
		opened := make(chan struct{})
		journalOpened = sync.OnceFunc(func() { close(opened) }) // again when it reopens
		go func() {
			appended <- New(paths).AppendOperation(ctx, domain.OperationRecord{ID: "op_exec", Type: domain.OpTypeExec,
				Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()), ManagerVersion: "0.25.0"})
		}()
		select {
		case <-opened:
		case err := <-appended:
			t.Errorf("the append did not open the journal before it finished: %v", err)
		case <-time.After(10 * time.Second):
			t.Error("the append never opened the journal")
		}
	}
	t.Cleanup(func() { beforeTrimRename, journalOpened = func() {}, func() {} })

	_, err := trimmer.trim(1000)
	require.NoError(t, err)
	select {
	case err := <-appended:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the append is still waiting after the trim let the journal go")
	}

	recs, err := New(paths).Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	require.Equal(t, []string{"op_exec", "op_03", "op_02", "op_01", "op_00"}, ids(recs))
}

// reads is what a reader is given, in the default order and the order
// operations last ran, by a store that has read nothing before.
func reads(t *testing.T, paths domain.Paths) (def, byLast []domain.OperationRecord) {
	t.Helper()
	def, err := New(paths).Operations(context.Background(), ports.Filter{})
	require.NoError(t, err)
	byLast, err = New(paths).Operations(context.Background(), ports.Filter{LastRun: true})
	require.NoError(t, err)
	return def, byLast
}

func filtered(recs []domain.OperationRecord, keep map[string]bool) []domain.OperationRecord {
	return slices.DeleteFunc(slices.Clone(recs), func(r domain.OperationRecord) bool { return !keep[r.ID] })
}

func ids(recs []domain.OperationRecord) []string {
	out := make([]string, len(recs))
	for i, r := range recs {
		out[i] = r.ID
	}
	return out
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data
}

// appendFactsRun journals a facts run that succeeds, in lines records.
func appendFactsRun(t *testing.T, s *Store, id string, lines int) {
	t.Helper()
	rec := domain.OperationRecord{ID: id, Type: domain.OpTypeTask, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()), ManagerVersion: "0.25.0", Flags: map[string]string{"facts": "true"}}
	for i := range lines {
		if i == lines-1 {
			rec.Status = domain.StatusSucceeded
		}
		rec.Steps = append(rec.Steps, domain.StepRecord{ID: fmt.Sprint("step-", i), Status: domain.StepSucceeded})
		require.NoError(t, s.AppendOperation(context.Background(), rec))
	}
}

// engineJournal writes n operations as the engine journals them, a whole
// record at each change, with operations interleaving as a resume or `exec`
// does, starts that tie on the second, facts runs that finish, fail, stop
// unfinished or need attention, and finals truncated past the line limit.
func engineJournal(rng *rand.Rand, n int) []byte {
	type running struct {
		rec  domain.OperationRecord
		left int
	}
	var (
		b       bytes.Buffer
		open    []*running
		started int
		base    = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	)
	write := func(rec domain.OperationRecord) {
		rec.SchemaVersion = domain.OperationSchemaVersion
		data, _ := json.Marshal(rec)
		b.Write(append(data, '\n'))
	}
	for started < n || len(open) > 0 {
		if started < n && (len(open) == 0 || rng.IntN(3) == 0) {
			rec := domain.OperationRecord{ID: fmt.Sprintf("op_%04d", started), Status: domain.StatusRunning,
				StartedAt: domain.NewTime(base.Add(time.Duration(started/3) * time.Second)), ManagerVersion: "0.25.0"}
			if rng.IntN(10) < 7 {
				rec.Type, rec.Flags = domain.OpTypeTask, map[string]string{"facts": "true"}
			} else {
				rec.Type = []domain.OperationType{domain.OpTypeApply, domain.OpTypeBackup, domain.OpTypeExec}[rng.IntN(3)]
			}
			started++
			open = append(open, &running{rec: rec, left: rng.IntN(5)})
			write(rec)
			continue
		}
		k := rng.IntN(len(open))
		r := open[k]
		r.rec.Steps = append(r.rec.Steps, domain.StepRecord{ID: fmt.Sprint("step-", len(r.rec.Steps)), Status: domain.StepSucceeded})
		if r.left > 0 {
			r.left--
			write(r.rec)
			continue
		}
		open = slices.Delete(open, k, k+1)
		switch rng.IntN(12) {
		case 0: // killed: never written again
			continue
		case 1:
			r.rec.Status = domain.StatusManualIntervention
		case 2:
			r.rec.Status = domain.StatusSucceeded
			write(r.rec)
			r.rec.Steps, r.rec.Flags = nil, map[string]string{"truncated": "step details exceeded the journal line limit"}
		case 3:
			r.rec.Status = domain.StatusFailed
		default:
			r.rec.Status = domain.StatusSucceeded
		}
		write(r.rec)
	}
	return b.Bytes()
}
