package state

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"syscall"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

// TrimJournal keeps the operation journal bounded (#719). It rewrites the file
// with each operation's latest record only, and moves the finished facts runs
// past the newest keepFacts to the journal's archive (#720), once either is
// worth a rewrite: the finished facts runs number more than keepFacts by a
// tenth, or the lines more than three an operation. It returns how many
// operations it moved.
//
// What it never drops: an operation that is unfinished or needs attention, any
// operation that is not a facts run, and the newest keepFacts facts runs. What
// it keeps reads as it did, in the default order and in the order operations
// last ran: each one's latest record is written at the line its first record
// was on and at the line its latest was, once when no other operation's line
// is between them. Only operations that interleaved take two lines.
//
// The rewrite holds the journal's lock, which every append takes, and is read
// back as a reader reads it before it replaces the file: the journal is what
// --resume reads after a crash, so a candidate that would read differently is
// discarded and the journal left as it was.
func (s *Store) TrimJournal(ctx context.Context, keepFacts int) (int, error) {
	keepFacts = max(keepFacts, 1)
	due, err := s.trimDue(keepFacts)
	if err != nil || !due {
		return 0, err
	}
	return s.trim(keepFacts)
}

// trim is TrimJournal past its trigger.
func (s *Store) trim(keepFacts int) (int, error) {
	path := s.paths.JournalFile()
	f, err := lockJournal(path, os.O_RDONLY)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, domain.Internal(err, "cannot lock the operation journal")
	}
	defer func() { _ = f.Close() }()
	removeLeftoverTrims(path)

	read, err := readLocked(f)
	if err != nil {
		return 0, err
	}
	kept, dropped := keptOperations(read.records, read.last, keepFacts)
	if dropped > 0 {
		if err := s.archive(f, read, kept); err != nil {
			return 0, err
		}
	}
	out, err := compacted(f, read, kept)
	if err != nil {
		return 0, err
	}
	if err := replaceJournal(path, f, out, read, kept); err != nil {
		return 0, err
	}
	return dropped, nil
}

// trimDue is TrimJournal's trigger, from what the store has read already, so
// an operation that leaves the journal short of it pays for no second read.
func (s *Store) trimDue(keepFacts int) (bool, error) {
	records, _, err := s.readJournal()
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	lines := s.journal.lines
	s.mu.Unlock()
	facts := 0
	for _, rec := range records {
		if rec.FinishedFactsRun() {
			facts++
		}
	}
	// facts > 1.1 × keepFacts, without a product that overflows.
	return lines > 3*len(records) || facts-keepFacts > keepFacts/10, nil
}

// journalRead is the journal under its lock, read as readJournal reads it,
// with a final line that has no newline but decodes given its line number.
type journalRead struct {
	journalCache
	trailingAt int    // that final line's number, 0 if there is none
	trailing   []byte // and its bytes
}

func readLocked(f *os.File) (journalRead, error) {
	info, err := f.Stat()
	if err != nil {
		return journalRead{}, domain.Internal(err, "cannot read the operation journal")
	}
	r := journalRead{journalCache: journalCache{file: info, at: map[string]int{}}}
	trailing := r.reduce(f)
	if r.file == nil {
		// Cut short: what was read is not the whole journal.
		return journalRead{}, domain.Internal(nil, "cannot read the whole operation journal")
	}
	if rec, ok := decodeRecord(trailing); ok {
		r.trailingAt, r.trailing = r.lines+1, bytes.TrimSpace(trailing)
		if i, seen := r.at[rec.ID]; seen {
			r.records[i], r.last[i] = rec, r.trailingAt
		} else {
			r.at[rec.ID] = len(r.records)
			r.records = append(r.records, rec)
			r.first = append(r.first, r.trailingAt)
			r.last = append(r.last, r.trailingAt)
		}
	}
	return r, nil
}

// keptOperations says which operations a trim keeps, and how many it drops:
// the finished facts runs past the newest keepFacts, newest by the line each
// was last written on.
func keptOperations(records []domain.OperationRecord, last []int, keepFacts int) ([]bool, int) {
	order := make([]int, len(records))
	for i := range order {
		order[i] = i
	}
	sort.Slice(order, func(a, b int) bool { return last[order[a]] > last[order[b]] })
	kept := make([]bool, len(records))
	facts, dropped := 0, 0
	for _, i := range order {
		kept[i] = true
		if records[i].FinishedFactsRun() {
			facts++
			if facts > keepFacts {
				kept[i] = false
				dropped++
			}
		}
	}
	return kept, dropped
}

// archive writes the latest record of each operation a trim drops to the
// journal's archive, the segment of the month its id was minted in (#720),
// before the trim replaces the journal: one stopped between the two leaves a
// record in both, which a reader of both reads once. Records are copied as
// they were written. The journal holds a month's operations together, so one
// entry is open at a time, and a month met again starts another.
func (s *Store) archive(f *os.File, read journalRead, kept []bool) error {
	month := map[int]time.Time{} // a dropped operation's latest line, to its month
	for i, rec := range read.records {
		if !kept[i] {
			month[read.last[i]] = minted(rec)
		}
	}
	base := s.paths.JournalArchive()
	var (
		entry *coldlog.Entry
		path  string
		err   error
	)
	add := func(line []byte, t time.Time) {
		if err != nil {
			return
		}
		if p := coldlog.Name(base, t); entry == nil || p != path {
			if err = commit(entry, path); err != nil {
				return
			}
			if entry, err = coldlog.NewEntry(); err != nil {
				return
			}
			path = p
		}
		err = entry.Add(line)
	}
	scanner := journalCache{file: read.file}
	scanner.scan(f, math.MaxInt64, func(line []byte, at lineAt) {
		if t, ok := month[at.n]; ok {
			add(line, t)
		}
	})
	if scanner.file == nil {
		return domain.Internal(nil, "cannot read the whole operation journal")
	}
	if t, ok := month[read.trailingAt]; ok && read.trailingAt > 0 {
		add(read.trailing, t)
	}
	if err == nil {
		err = commit(entry, path)
	}
	if err != nil {
		return domain.Internal(err, "cannot archive what the trim drops, so the operation journal is left as it was")
	}
	return nil
}

// commit appends entry to the segment at path, if there is one.
func commit(entry *coldlog.Entry, path string) error {
	if entry == nil {
		return nil
	}
	return entry.Commit(path, 0o640)
}

// minted is when rec's operation id was minted, or when it started for an id
// that is not one this manager writes.
func minted(rec domain.OperationRecord) time.Time {
	if t, ok := mintedAt(rec.ID); ok {
		return t
	}
	return rec.StartedAt.Time
}

// compacted is the journal a trim writes. Records are copied as they were
// written, never encoded again, so a field a newer manager wrote is kept. An
// operation whose latest record was truncated (AppendOperation) also keeps its
// last record that still has its steps, at its first position.
func compacted(f *os.File, read journalRead, kept []bool) ([]byte, error) {
	latest := map[int]int{} // a kept operation's latest line, to the operation
	truncated := map[string]int{}
	for i, rec := range read.records {
		if !kept[i] {
			continue
		}
		latest[read.last[i]] = i
		if rec.Flags["truncated"] != "" && len(rec.Steps) == 0 && read.first[i] != read.last[i] {
			truncated[rec.ID] = i
		}
	}

	lines := make([][]byte, len(read.records))
	withSteps := map[int][]byte{}
	if i, ok := latest[read.trailingAt]; ok && read.trailingAt > 0 {
		lines[i] = read.trailing
	}
	scanner := journalCache{file: read.file}
	scanner.scan(f, math.MaxInt64, func(line []byte, at lineAt) {
		if i, ok := latest[at.n]; ok {
			lines[i] = bytes.Clone(line)
			return
		}
		if len(truncated) == 0 {
			return
		}
		id, ok := leadingID(line)
		i, mine := truncated[id]
		if !ok || !mine || at.n > read.last[i] {
			return
		}
		if rec, ok := decodeRecord(line); ok && rec.ID == id && len(rec.Steps) > 0 {
			withSteps[i] = bytes.Clone(line)
		}
	})

	if scanner.file == nil {
		return nil, domain.Internal(nil, "cannot read the whole operation journal")
	}

	type place struct{ line, op int }
	var places []place
	for i := range read.records {
		if !kept[i] {
			continue
		}
		if lines[i] == nil {
			return nil, domain.Internal(nil, "cannot read operation %s's latest record again", read.records[i].ID)
		}
		places = append(places, place{read.first[i], i})
		if read.last[i] != read.first[i] {
			places = append(places, place{read.last[i], i})
		}
	}
	slices.SortFunc(places, func(a, b place) int { return a.line - b.line })

	var out bytes.Buffer
	write := func(line []byte) {
		out.Write(line)
		out.WriteByte('\n')
	}
	for k := 0; k < len(places); k++ {
		i := places[k].op
		firstPlace := places[k].line == read.first[i]
		if firstPlace && withSteps[i] != nil {
			write(withSteps[i])
		}
		if !firstPlace || read.first[i] == read.last[i] || withSteps[i] == nil {
			write(lines[i])
		}
		// Its latest place next: the line just written is it.
		if firstPlace && k+1 < len(places) && places[k+1].op == i {
			if withSteps[i] != nil {
				write(lines[i])
			}
			k++
		}
	}
	return out.Bytes(), nil
}

// replaceJournal writes out beside the journal, reads it back as a reader
// would, and renames it into place only if every operation kept reads as it
// did in both orders. It keeps the journal's mode.
func replaceJournal(path string, held *os.File, out []byte, read journalRead, kept []bool) error {
	info, err := held.Stat()
	if err != nil {
		return domain.Internal(err, "cannot read the operation journal")
	}
	dir := filepath.Dir(path)
	t, err := os.CreateTemp(dir, trimPrefix(path)+"*")
	if err != nil {
		return domain.Internal(err, "cannot write the trimmed operation journal")
	}
	defer func() {
		_ = t.Close()
		_ = os.Remove(t.Name())
	}()
	if err := t.Chmod(info.Mode().Perm()); err != nil {
		return domain.Internal(err, "cannot write the trimmed operation journal")
	}
	if _, err := t.Write(out); err != nil {
		return domain.Internal(err, "cannot write the trimmed operation journal")
	}
	if err := t.Sync(); err != nil {
		return domain.Internal(err, "cannot flush the trimmed operation journal")
	}
	again, err := readLocked(t)
	if err != nil {
		return err
	}
	if !readsAsBefore(read, kept, again) {
		return domain.Internal(nil, "the trimmed operation journal would read differently, so the journal is left as it was")
	}
	if err := t.Close(); err != nil {
		return domain.Internal(err, "cannot write the trimmed operation journal")
	}
	beforeTrimRename()
	if err := os.Rename(t.Name(), path); err != nil {
		return domain.Internal(err, "cannot replace the operation journal")
	}
	atomicfs.SyncDir(dir)
	return nil
}

// readsAsBefore reports whether again holds the operations kept, each with
// the record it had, in the order they first appeared and the order they were
// last written, which is everything Operations reads from a journal.
func readsAsBefore(read journalRead, kept []bool, again journalRead) bool {
	var want []int
	for i := range read.records {
		if kept[i] {
			want = append(want, i)
		}
	}
	if len(again.records) != len(want) || again.trailingAt != 0 {
		return false
	}
	for j, i := range want {
		if !reflect.DeepEqual(again.records[j], read.records[i]) {
			return false
		}
	}
	byLast := func(ids []int, last []int) []int {
		out := slices.Clone(ids)
		slices.SortFunc(out, func(a, b int) int { return last[a] - last[b] })
		return out
	}
	all := make([]int, len(again.records))
	for j := range all {
		all[j] = j
	}
	wantByLast, gotByLast := byLast(want, read.last), byLast(all, again.last)
	for k := range wantByLast {
		if read.records[wantByLast[k]].ID != again.records[gotByLast[k]].ID {
			return false
		}
	}
	return true
}

// beforeTrimRename runs between a trim's read of the journal and its rename,
// for a test to append there.
var beforeTrimRename = func() {}

// journalOpened runs between opening the journal and locking it, for a test
// to know an append opened the file a trim is about to replace.
var journalOpened = func() {}

// trimPrefix names the files a trim writes beside the journal.
func trimPrefix(path string) string { return "." + filepath.Base(path) + ".trim-" }

// removeLeftoverTrims removes what a trim killed before its rename left. Under
// the journal's lock no other trim is writing one.
func removeLeftoverTrims(path string) {
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), trimPrefix(path)+"*"))
	for _, p := range left {
		_ = os.Remove(p)
	}
}

// lockJournal opens the journal and takes the lock appends and the trim share.
// A trim replaces the file, so one that waited on the file a trim has just
// replaced closes it, which lets its lock go, and opens what is there now.
func lockJournal(path string, flag int) (*os.File, error) {
	for {
		f, err := os.OpenFile(path, flag, 0o640)
		if err != nil {
			return nil, err
		}
		journalOpened()
		if err := flock(f); err != nil {
			_ = f.Close()
			return nil, err
		}
		held, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		now, err := os.Stat(path)
		if err == nil && os.SameFile(held, now) {
			return f, nil
		}
		_ = f.Close()
		if err != nil && (!errors.Is(err, fs.ErrNotExist) || flag&os.O_CREATE == 0) {
			return nil, err
		}
	}
}

func flock(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
