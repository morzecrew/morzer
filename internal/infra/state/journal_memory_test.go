//go:build linux || darwin

package state_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/ports"
)

const journalReadChildEnv = "MORZER_TEST_JOURNAL_READ_ROOT"

// Reading the journal costs memory for the operations it names, not for the
// lines it holds.
//
// Operations only append to the journal, which a trim compacts only past three
// lines an operation (#719), and an operation writes about a dozen lines, one
// at each change of status. Every command reads it, so a
// read that held every line made each command on a machine cost more the
// longer the machine had run: about 30 KiB per operation it had ever run, on
// the 512 MB hosts most likely to be killed for it (#573).
//
// Measured as the peak resident set of a child process, because the records a
// read holds are garbage the moment it returns: nothing in this process can
// see a peak held only during the read. Two journals of the same operations,
// one written once per operation and one twelve times, must cost about the
// same: with each record's keys in the order the manager writes them, and in
// another, as a hand edit or another writer leaves them, where every line is
// decoded to find whose it is.
func TestReadingTheJournalCostsItsOperationsNotItsLines(t *testing.T) {
	if root := os.Getenv(journalReadChildEnv); root != "" {
		recs, err := state.New(domain.PathsUnder(root, "demo")).Operations(context.Background(), ports.Filter{})
		if err != nil {
			t.Fatal(err)
		}
		fmt.Printf("read %d operations\n", len(recs))
		return
	}

	const operations = 2000
	for _, reordered := range []bool{false, true} {
		once := peakReading(t, journalOf(t, operations, 1, reordered), operations)
		often := peakReading(t, journalOf(t, operations, 12, reordered), operations)
		t.Logf("peak resident set, keys reordered %t: %d for one line an operation, %d for twelve", reordered, once, often)
		if often > once*3/2 {
			t.Errorf("a journal of %d operations at twelve lines each, keys reordered %t, peaked at %d, against %d at one line each: "+
				"the read holds every line rather than every operation", operations, reordered, often, once)
		}
	}
}

// journalOf writes a journal of five-step task operations, each written lines
// times as the engine writes it: once at the start, then at each step's change
// of status, then at the end, with each record's keys in alphabetical order if
// reordered, so no line starts with the ID it holds. It returns the root the
// journal is under.
//
// Written a line at a time: the peak a child reports includes this process's
// own, which it starts from, so building a journal whole here would be
// measured as the read's.
func journalOf(t testing.TB, operations, lines int, reordered bool) string {
	t.Helper()
	root := t.TempDir()
	path := domain.PathsUnder(root, "demo").JournalFile()
	write(t, path, "")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	w := bufio.NewWriter(f)

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range operations {
		rec := domain.OperationRecord{
			SchemaVersion: domain.OperationSchemaVersion, ID: fmt.Sprintf("op_%026d", i),
			Type: domain.OpTypeTask, Status: domain.StatusRunning,
			StartedAt: domain.NewTime(base.Add(time.Duration(i) * time.Hour)), ManagerVersion: "0.22.0",
			Flags: map[string]string{"task": "facts", "service": "app", "facts": "true"},
		}
		for _, id := range []string{"render-secrets", "render-config", "render-compose", "check-service", "run-task"} {
			rec.Steps = append(rec.Steps, domain.StepRecord{
				ID: id, Status: domain.StepSucceeded, DurationMS: 1234, Idempotent: true,
				Message: "rendered and verified against the release",
			})
		}
		for line := range lines {
			if line == lines-1 {
				rec.Status = domain.StatusSucceeded
			}
			data, err := json.Marshal(rec)
			if err != nil {
				t.Fatal(err)
			}
			if reordered {
				var keys map[string]any
				if err := json.Unmarshal(data, &keys); err != nil {
					t.Fatal(err)
				}
				if data, err = json.Marshal(keys); err != nil {
					t.Fatal(err)
				}
			}
			_, _ = w.Write(append(data, '\n'))
		}
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	return root
}

// peakReading reads the journal under root in a fresh process of this test
// binary and returns that process's peak resident set, in the unit the kernel
// reports it in. The child says how many operations it read, so a child that
// read nothing cannot pass for a cheap one.
func peakReading(t *testing.T, root string, operations int) int64 {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestReadingTheJournalCostsItsOperationsNotItsLines$", "-test.count=1")
	// A collector that runs often, so the peak is what the read holds and not
	// how much garbage it was let pile up first: at the default, that slack
	// alone varies by a third from one run to the next.
	cmd.Env = append(os.Environ(), journalReadChildEnv+"="+root, "GOGC=20")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("the child reading the journal failed: %v\n%s", err, out)
	}
	if want := fmt.Sprintf("read %d operations", operations); !strings.Contains(string(out), want) {
		t.Fatalf("the child did not say %q, so what it measured is not the read:\n%s", want, out)
	}
	usage, ok := cmd.ProcessState.SysUsage().(*syscall.Rusage)
	if !ok {
		t.Fatalf("no resource usage for the child on this platform")
	}
	return usage.Maxrss
}
