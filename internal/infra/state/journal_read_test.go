package state

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A read gives what decoding every line of the journal gives, read whole or a
// piece at a time as it is appended: the latest record of each operation that
// decodes, where the first that decodes was, from the line it was read from.
//
// The journals are random, with what crashes and other writers leave: a torn
// append the next one runs into, a line that is not a record, a record whose
// keys are in another order or whose ID holds an escape, one that is JSON but
// not a record, blank lines, CRLF endings and lines too long to keep.
func TestAReadGivesWhatDecodingEveryLineGives(t *testing.T) {
	for seed := range uint64(300) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 646))
			data := randomJournal(rng, seed%30 == 0)

			paths := domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, data)
			wantRecords, wantLast := readEveryLine(data)
			s := New(paths)
			for range 2 {
				records, last, err := s.readJournal()
				require.NoError(t, err)
				require.Equal(t, wantRecords, records)
				require.Equal(t, wantLast, last)
			}

			// The same journal appended in pieces, cut anywhere, a line
			// included, and read after each.
			paths = domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, nil)
			s = New(paths)
			for from := 0; from < len(data); {
				to := min(len(data), from+1+rng.IntN(len(data)/3+1))
				appendJournal(t, paths, data[from:to])
				from = to
				wantRecords, wantLast := readEveryLine(data[:to])
				records, last, err := s.readJournal()
				require.NoError(t, err)
				require.Equal(t, wantRecords, records, "after %d of %d bytes", to, len(data))
				require.Equal(t, wantLast, last, "after %d of %d bytes", to, len(data))
			}
		})
	}
}

// A line is kept up to maxJournalLine bytes before its newline, both bytes of
// CRLF left out as LF is, as decoding every line kept it.
func TestALineAtTheLimitIsKeptWithEitherNewline(t *testing.T) {
	for _, eol := range []string{"\n", "\r\n"} {
		for _, over := range []int{0, 1} {
			line := []byte(`{"schema_version":1,"id":"op_a","x":"`)
			line = append(line, bytes.Repeat([]byte("x"), maxJournalLine+over-len(line)-2)...)
			data := slices.Concat(journalOfRecords(t, "op_b"), line, []byte(`"}`+eol))

			paths := domain.PathsUnder(t.TempDir(), "demo")
			writeJournal(t, paths, data)
			records, last, err := New(paths).readJournal()
			require.NoError(t, err)
			wantRecords, wantLast := readEveryLine(data)
			require.Len(t, wantRecords, 2-over)
			require.Equal(t, wantRecords, records, "%q, %d over the limit", eol, over)
			require.Equal(t, wantLast, last, "%q, %d over the limit", eol, over)
		}
	}
}

// A rescan cut short, by a read that fails or a journal cut back as it was
// read, returns, and leaves nothing for the next read to continue from. What
// reduce took in before it, the operations it placed, would otherwise be kept
// ahead of the ones the rescan did not reach, which the next read places after
// them.
func TestARescanCutShortLeavesNothingToContinue(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	whole := slices.Concat(journalOfRecords(t, "op_a", "op_b"), []byte(`{"schema_version":1,"id":"op_a","status":`+"\n"))
	writeJournal(t, paths, whole)
	f, err := os.Open(paths.JournalFile())
	require.NoError(t, err)
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	require.NoError(t, err)

	// Read whole, as reduce reads before it rescans op_a, whose latest line
	// is torn; then cut back before the rescan reads it again.
	c := journalCache{file: info, at: map[string]int{}}
	c.scan(f, math.MaxInt64, func([]byte, lineAt) {})
	require.NoError(t, os.Truncate(paths.JournalFile(), 0))
	c.rescan(f, 0, 0, map[string]bool{"op_a": true})

	require.NoError(t, os.WriteFile(paths.JournalFile(), whole, 0o640))
	info, err = f.Stat()
	require.NoError(t, err)
	require.False(t, c.continues(f, info))
}

// A journal moved aside, as `remove` moves it, or written anew is read anew,
// not as lines appended to the one read before.
func TestAJournalReplacedIsReadAnew(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	s := New(paths)
	first := journalOfRecords(t, "op_a", "op_b", "op_c")
	writeJournal(t, paths, first)
	_, _, err := s.readJournal()
	require.NoError(t, err)

	moved := journalOfRecords(t, "op_d", "op_e", "op_f", "op_g")
	require.NoError(t, os.Rename(paths.JournalFile(), paths.JournalFile()+".removed"))
	writeJournal(t, paths, moved)
	records, _, err := s.readJournal()
	require.NoError(t, err)
	want, _ := readEveryLine(moved)
	require.Equal(t, want, records)

	rewritten := journalOfRecords(t, "op_h", "op_i", "op_j", "op_k", "op_l")
	require.NoError(t, os.WriteFile(paths.JournalFile(), rewritten, 0o640))
	records, _, err = s.readJournal()
	require.NoError(t, err)
	want, _ = readEveryLine(rewritten)
	require.Equal(t, want, records)

	require.NoError(t, os.Remove(paths.JournalFile()))
	records, _, err = s.readJournal()
	require.NoError(t, err)
	require.Empty(t, records)
}

// What a reader is given is its own: changing it changes nothing the next
// reader is given.
func TestARecordReadIsTheReadersOwn(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	writeJournal(t, paths, journalOfRecords(t, "op_a"))
	s := New(paths)
	ctx := context.Background()

	recs, err := s.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	recs[0].Steps[0].Message = "changed"
	recs[0].Flags["task"] = "changed"
	recs[0].Error.Message = "changed"

	again, err := s.Operations(ctx, ports.Filter{})
	require.NoError(t, err)
	require.Equal(t, "rendered", again[0].Steps[0].Message)
	require.Equal(t, "facts", again[0].Flags["task"])
	require.Equal(t, "failed", again[0].Error.Message)
}

// readEveryLine is how the journal was read before #646, every line decoded:
// what a read must give.
func readEveryLine(data []byte) (records []domain.OperationRecord, last []int) {
	var (
		at      = map[string]int{}
		r       = bufio.NewReaderSize(bytes.NewReader(data), 64*1024)
		buf     []byte
		tooLong bool
		n       int
	)
	for {
		chunk, isPrefix, err := r.ReadLine()
		if len(chunk) > 0 && !tooLong {
			if len(buf)+len(chunk) > maxJournalLine {
				tooLong = true
				buf = buf[:0]
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == nil && isPrefix {
			continue
		}
		n++
		if !tooLong {
			if line := bytes.TrimSpace(buf); len(line) > 0 {
				var rec domain.OperationRecord
				if json.Unmarshal(line, &rec) == nil {
					if i, seen := at[rec.ID]; seen {
						records[i], last[i] = rec, n
					} else {
						at[rec.ID] = len(records)
						records = append(records, rec)
						last = append(last, n)
					}
				}
			}
		}
		buf, tooLong = buf[:0], false
		if err != nil {
			return records, last
		}
	}
}

// randomJournal writes the lines of a journal as crashes and writers other
// than AppendOperation can leave it, with a line too long to keep if long.
func randomJournal(rng *rand.Rand, long bool) []byte {
	var (
		b    bytes.Buffer
		ids  []string // operations with a whole record on a line of its own
		base = time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	)
	eol := func() string {
		if rng.IntN(10) == 0 {
			return "\r\n"
		}
		return "\n"
	}
	record := func(id string) domain.OperationRecord {
		rec := domain.OperationRecord{
			SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: domain.OpTypeTask,
			Status:    []domain.OperationStatus{domain.StatusRunning, domain.StatusSucceeded, domain.StatusFailed}[rng.IntN(3)],
			StartedAt: domain.NewTime(base.Add(time.Duration(rng.IntN(3)) * time.Second)), ManagerVersion: "0.23.0",
		}
		for i := range rng.IntN(3) {
			rec.Steps = append(rec.Steps, domain.StepRecord{ID: fmt.Sprint("step-", i), Status: domain.StepSucceeded})
		}
		if rng.IntN(2) == 0 {
			rec.Flags = map[string]string{"task": fmt.Sprint(rng.IntN(5))}
		}
		return rec
	}
	pick := func() string {
		if len(ids) == 0 || rng.IntN(4) == 0 {
			return fmt.Sprintf("op_%02d", rng.IntN(40))
		}
		return ids[rng.IntN(len(ids))]
	}
	lines := 10 + rng.IntN(50)
	longAt := -1
	if long {
		longAt = rng.IntN(lines)
	}
	for line := range lines {
		if line == longAt {
			b.WriteString(`{"schema_version":1,"id":"op_long","x":"` + strings.Repeat("x", maxJournalLine) + `"}` + eol())
		}
		torn := b.Len() > 0 && b.Bytes()[b.Len()-1] != '\n'
		switch k := rng.IntN(100); {
		case k < 55:
			id := pick()
			data, _ := json.Marshal(record(id))
			b.Write(data)
			b.WriteString(eol())
			if !torn {
				ids = append(ids, id)
			}
		case k < 63: // torn: no newline, so the next line runs into it
			data, _ := json.Marshal(record(pick()))
			b.Write(data[:rng.IntN(len(data))])
		case k < 70: // keys in another order
			data, _ := json.Marshal(record(pick()))
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			data, _ = json.Marshal(m)
			b.Write(data)
			b.WriteString(eol())
		case k < 75: // an ID that holds an escape
			data, _ := json.Marshal(record(fmt.Sprintf(`op_"%d<`, rng.IntN(3))))
			b.Write(data)
			b.WriteString(eol())
		case k < 82:
			b.WriteString([]string{"", "  ", "not json", "{}", `{"schema_version":1,"id":"op_07"}`}[rng.IntN(5)] + eol())
		case k < 88: // JSON, but not a record
			fmt.Fprintf(&b, `{"schema_version":1,"id":%q,"steps":"none"}%s`, pick(), eol())
		}
	}
	return b.Bytes()
}

// journalOfRecords is a journal of one whole record for each of ids.
func journalOfRecords(t *testing.T, ids ...string) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, id := range ids {
		data, err := json.Marshal(domain.OperationRecord{
			SchemaVersion: domain.OperationSchemaVersion, ID: id, Type: domain.OpTypeTask,
			Status: domain.StatusFailed, ManagerVersion: "0.23.0",
			Steps: []domain.StepRecord{{ID: "render", Status: domain.StepSucceeded, Message: "rendered"}},
			Flags: map[string]string{"task": "facts"},
			Error: &domain.Error{Code: "E", Message: "failed"},
		})
		require.NoError(t, err)
		b.Write(append(data, '\n'))
	}
	return b.Bytes()
}

func writeJournal(t *testing.T, paths domain.Paths, data []byte) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(paths.JournalFile()), 0o750))
	require.NoError(t, os.WriteFile(paths.JournalFile(), data, 0o640))
}

func appendJournal(t *testing.T, paths domain.Paths, data []byte) {
	t.Helper()
	f, err := os.OpenFile(paths.JournalFile(), os.O_WRONLY|os.O_APPEND, 0o640)
	require.NoError(t, err)
	_, err = f.Write(data)
	require.NoError(t, errors.Join(err, f.Close()))
}
