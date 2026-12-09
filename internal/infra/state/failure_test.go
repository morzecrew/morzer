package state_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/ports"
)

// The state store is what `--resume` reads after a crash, so the interesting
// cases are the ones a crash produces: a half-written journal line, a file
// that was truncated, a schema from a manager that has not been installed yet.
// The contract suite covers the happy paths; these are what a machine looks
// like when something already went wrong.

func store(t *testing.T) (*state.Store, domain.Paths) {
	t.Helper()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	return state.New(paths), paths
}

func installation() domain.Installation {
	return domain.Installation{
		ID:        "01JZZ0000000000000000000AB",
		Product:   "demo",
		CreatedAt: domain.NewTime(time.Now()),
	}
}

func write(t testing.TB, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
		t.Fatal(err)
	}
}

func TestLoadingAnInstallationThatWasNeverCreated(t *testing.T) {
	s, _ := store(t)

	exists, err := s.InstallationExists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Error("a fresh directory reported an installation")
	}

	_, err = s.LoadInstallation(context.Background())
	if err == nil {
		t.Fatal("a missing installation loaded")
	}
	de := domain.AsError(err)
	if !strings.Contains(de.Hint, "morzer init") {
		t.Errorf("hint %q does not tell a new operator what to run", de.Hint)
	}
}

func TestInstallationStateThatIsNotJSON(t *testing.T) {
	s, paths := store(t)
	write(t, paths.InstallationState(), "{this was half-written when the power went")

	_, err := s.LoadInstallation(context.Background())
	if err == nil {
		t.Fatal("a corrupt installation state loaded")
	}
	de := domain.AsError(err)
	if !strings.Contains(de.Message, "not valid JSON") {
		t.Errorf("message %q does not say what is wrong", de.Message)
	}
	if !strings.Contains(de.Hint, "backup") {
		t.Errorf("hint %q does not offer a way out", de.Hint)
	}
}

// TestAnInstallationFromANewerManagerIsRefusedClearly is half of the
// compatibility rule: a new manager works with an old installation, and an old
// manager refuses a new one rather than guessing.
func TestAnInstallationFromANewerManagerIsRefusedClearly(t *testing.T) {
	s, paths := store(t)
	write(t, paths.InstallationState(),
		`{"schema_version":99,"installation":{"schema_version":99,"id":"01JZZ0000000000000000000AB","product":"demo"}}`)

	_, err := s.LoadInstallation(context.Background())
	if err == nil {
		t.Fatal("an installation from the future was loaded and would then be " +
			"written back in the older shape")
	}
	if !strings.Contains(err.Error(), "99") {
		t.Errorf("the refusal does not name the schema it found: %v", err)
	}
}

// TestAnInstallationFromAnOlderSchemaHasNoMigrationPathYet records the state
// of the migration ladder: there is exactly one schema, so anything below it
// is refused rather than silently upgraded.
func TestAnInstallationFromAnOlderSchemaHasNoMigrationPathYet(t *testing.T) {
	if domain.InstallationSchemaVersion < 2 {
		t.Skip("only one schema version exists, so there is nothing older")
	}

	s, paths := store(t)
	write(t, paths.InstallationState(),
		`{"schema_version":1,"installation":{"id":"01JZZ0000000000000000000AB","product":"demo"}}`)

	_, err := s.LoadInstallation(context.Background())
	if err == nil {
		t.Fatal("a schema with no migration path was loaded anyway")
	}
	if !strings.Contains(err.Error(), "no migration path") {
		t.Errorf("the refusal does not say a migration is missing: %v", err)
	}
}

func TestSavingAnInvalidInstallationIsRefusedBeforeItReachesDisk(t *testing.T) {
	s, paths := store(t)

	err := s.SaveInstallation(context.Background(), domain.Installation{Product: "demo"})
	if err == nil {
		t.Fatal("an installation with no ID was written")
	}
	if _, statErr := os.Stat(paths.InstallationState()); statErr == nil {
		t.Error("the invalid state reached disk before being refused, so a " +
			"later read finds it")
	}
}

func TestSaveAndLoadRoundTrip(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	want := installation()
	if err := s.SaveInstallation(ctx, want); err != nil {
		t.Fatal(err)
	}

	got, err := s.LoadInstallation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != want.ID || got.Product != want.Product {
		t.Errorf("round trip lost data: %+v", got)
	}
	// Filled in on the way out, so an installation written by an older
	// manager gets a version rather than a zero.
	if got.SchemaVersion != domain.InstallationSchemaVersion {
		t.Errorf("SchemaVersion = %d, want %d", got.SchemaVersion,
			domain.InstallationSchemaVersion)
	}
}

// TestNoReleaseInstalledIsANormalState, not an error: `status` on a fresh
// machine has to work.
func TestNoReleaseInstalledIsANormalState(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	for name, read := range map[string]func() (domain.ReleaseRecord, error){
		"current":  func() (domain.ReleaseRecord, error) { return s.CurrentRelease(ctx) },
		"previous": func() (domain.ReleaseRecord, error) { return s.PreviousRelease(ctx) },
	} {
		rec, err := read()
		if err != nil {
			t.Errorf("%s release on a fresh machine failed: %v", name, err)
		}
		if !rec.IsZero() {
			t.Errorf("%s release returned something from nothing: %+v", name, rec)
		}
	}
}

func TestACorruptReleaseRecordIsReportedRatherThanIgnored(t *testing.T) {
	s, paths := store(t)
	write(t, paths.CurrentReleaseFile(), "not json at all")

	_, err := s.CurrentRelease(context.Background())
	if err == nil {
		t.Fatal("a corrupt release record was read as no release, which would " +
			"make `rollback` think there was nothing to roll back from")
	}
	if !strings.Contains(err.Error(), "not valid JSON") {
		t.Errorf("the failure does not say what is wrong: %v", err)
	}
}

// TestReapplyingTheSameReleaseKeepsThePreviousPointer. After `apply` runs
// twice, rollback must still reach the release before this one.
func TestReapplyingTheSameReleaseKeepsThePreviousPointer(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	v1 := domain.ReleaseRecord{Version: domain.MustParseVersion("1.0.0"), Root: "/opt/demo/1.0.0"}
	v2 := domain.ReleaseRecord{Version: domain.MustParseVersion("2.0.0"), Root: "/opt/demo/2.0.0"}

	if err := s.SetCurrentRelease(ctx, v1); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCurrentRelease(ctx, v2); err != nil {
		t.Fatal(err)
	}
	if err := s.SetCurrentRelease(ctx, v2); err != nil {
		t.Fatal(err)
	}

	prev, err := s.PreviousRelease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got := prev.Version.String(); got != "1.0.0" {
		t.Errorf("previous = %s, want 1.0.0: re-applying the same release "+
			"clobbered the rollback target", got)
	}
}

// TestTheFirstReleaseHasNoPrevious, and rollback has to be able to tell.
func TestTheFirstReleaseHasNoPrevious(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	if err := s.SetCurrentRelease(ctx,
		domain.ReleaseRecord{Version: domain.MustParseVersion("1.0.0")}); err != nil {
		t.Fatal(err)
	}

	prev, err := s.PreviousRelease(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !prev.IsZero() {
		t.Errorf("a first install has a previous release: %+v", prev)
	}
}

// TestACorruptFinalJournalLineIsDiscardedNotFatal is the crash case: the
// operation that line described is, by definition, one that did not finish,
// and the record before it still says where things stood.
func TestACorruptFinalJournalLineIsDiscardedNotFatal(t *testing.T) {
	s, paths := store(t)
	ctx := context.Background()

	good := domain.OperationRecord{
		ID: "01JAAA0000000000000000000A", Type: domain.OpTypeUpdate,
		Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()),
	}
	if err := s.AppendOperation(ctx, good); err != nil {
		t.Fatal(err)
	}

	// A partial line, exactly as a crash mid-append leaves one.
	f, err := os.OpenFile(paths.JournalFile(), os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"id":"01JBBB000000000000000000` + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	recs, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		t.Fatalf("one bad line made the whole journal unreadable, which breaks "+
			"`status` and `doctor` exactly when they are needed: %v", err)
	}
	if len(recs) != 1 || recs[0].ID != good.ID {
		t.Errorf("the surviving record was lost: %+v", recs)
	}
}

// One overlong line -- external corruption, or a record from a future manager
// -- must not hide every record after it. The crashed operation --resume needs
// to find is often exactly the one recorded last.
func TestAnOverlongJournalLineHidesOnlyItself(t *testing.T) {
	s, paths := store(t)
	ctx := context.Background()

	before := domain.OperationRecord{
		ID: "01JAAA0000000000000000000A", Type: domain.OpTypeUpdate,
		Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()),
	}
	if err := s.AppendOperation(ctx, before); err != nil {
		t.Fatal(err)
	}

	f, err := os.OpenFile(paths.JournalFile(), os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(strings.Repeat("x", 2<<20) + "\n"); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	after := domain.OperationRecord{
		ID: "01JCCC0000000000000000000C", Type: domain.OpTypeUpdate,
		Status: domain.StatusInterrupted, StartedAt: domain.NewTime(time.Now()),
	}
	if err := s.AppendOperation(ctx, after); err != nil {
		t.Fatal(err)
	}

	recs, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, r := range recs {
		ids[r.ID] = true
	}
	if !ids[before.ID] || !ids[after.ID] {
		t.Errorf("records on either side of an overlong line were lost: %v", ids)
	}
}

func TestReadingAJournalThatDoesNotExistYet(t *testing.T) {
	s, _ := store(t)

	recs, err := s.Operations(context.Background(), ports.Filter{})
	if err != nil {
		t.Fatalf("a machine with no history failed: %v", err)
	}
	if len(recs) != 0 {
		t.Errorf("records appeared from nothing: %+v", recs)
	}

	if _, found, err := s.LastOperation(context.Background()); err != nil || found {
		t.Errorf("LastOperation on an empty journal: found=%v err=%v", found, err)
	}
}

// The first record on a machine creates the directories above the layout. On
// a Mac the user who runs Docker Desktop has to list each one on the way to a
// bind (RFC 0055 decision 16), so they are 0755 whatever the umask. The
// layout's own directories it creates are no wider than 0750 until init sets
// their modes. Not parallel: the umask is the process's.
func TestTheFirstRecordLeavesTheDirectoriesAboveTheLayoutListable(t *testing.T) {
	for _, mask := range []int{0o022, 0o077} {
		t.Run(fmt.Sprintf("umask %04o", mask), func(t *testing.T) {
			defer syscall.Umask(syscall.Umask(mask))

			base := t.TempDir()
			paths := domain.PathsUnder(filepath.Join(base, "root"), "demo")
			rec := domain.OperationRecord{
				ID: "01JAAA0000000000000000000A", Type: domain.OpTypeUpdate,
				Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()),
			}
			if err := state.New(paths).AppendOperation(context.Background(), rec); err != nil {
				t.Fatal(err)
			}

			for path := filepath.Dir(paths.VarDir); path != base; path = filepath.Dir(path) {
				if got := perm(t, path); got != 0o755 {
					t.Errorf("%s: mode %04o, want 0755", path, got)
				}
			}
			for _, dir := range []string{paths.VarDir, paths.ManagerDir()} {
				if got := perm(t, dir); got&^0o750 != 0 {
					t.Errorf("%s: mode %04o, wider than 0750", dir, got)
				}
			}
		})
	}
}

func perm(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// TestAnOversizeRecordIsTruncatedRatherThanDropped. A journal entry saying
// "this happened, details elided" is far more useful than a missing one.
func TestAnOversizeRecordIsTruncatedRatherThanDropped(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	steps := make([]domain.StepRecord, 0, 20000)
	for i := range 20000 {
		steps = append(steps, domain.StepRecord{
			ID:      strings.Repeat("a-very-long-step-name", 4),
			Status:  domain.StepSucceeded,
			Message: strings.Repeat("x", 64) + string(rune('a'+i%26)),
		})
	}

	rec := domain.OperationRecord{
		ID: "01JCCC0000000000000000000A", Type: domain.OpTypeUpdate,
		Status: domain.StatusSucceeded, StartedAt: domain.NewTime(time.Now()),
		Steps: steps,
	}
	if err := s.AppendOperation(ctx, rec); err != nil {
		t.Fatalf("an oversize record was dropped instead of truncated: %v", err)
	}

	got, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("the truncated record did not survive the round trip: %+v", got)
	}
	if len(got[0].Steps) != 0 {
		t.Error("the step list was not the thing dropped")
	}
	if got[0].Flags["truncated"] == "" {
		t.Error("the record does not say that detail was elided, so a reader " +
			"would think the operation had no steps")
	}
}

func TestOperationsCollapsesEachIDToItsLatestState(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	base := time.Now()
	for _, rec := range []domain.OperationRecord{
		{ID: "op-a", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
			StartedAt: domain.NewTime(base)},
		{ID: "op-a", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(base)},
		{ID: "op-b", Type: domain.OpTypeBackup, Status: domain.StatusFailed,
			StartedAt: domain.NewTime(base.Add(time.Minute))},
	} {
		if err := s.AppendOperation(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	all, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 {
		t.Fatalf("got %d operations for 2 ids: %+v", len(all), all)
	}
	// Newest first, which is the order `status` prints.
	if all[0].ID != "op-b" {
		t.Errorf("the newest operation is not first: %+v", all)
	}
	for _, rec := range all {
		if rec.ID == "op-a" && rec.Status != domain.StatusSucceeded {
			t.Errorf("op-a is reported as %s, not its latest state", rec.Status)
		}
	}
}

// Within one second, operations are ordered by when each first reached the
// journal, which it writes once it holds the lock: not by ID, which is minted
// before the lock, and not by a record written later, as when a killed task is
// marked interrupted after another operation has run.
func TestOperationsOrderOneSecondByTheFirstRecord(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	at := domain.NewTime(time.Now())
	for _, rec := range []domain.OperationRecord{
		{ID: "op-2", Type: domain.OpTypeStop, Status: domain.StatusRunning, StartedAt: at},
		{ID: "op-1", Type: domain.OpTypeStart, Status: domain.StatusRunning, StartedAt: at},
		{ID: "op-2", Type: domain.OpTypeStop, Status: domain.StatusSucceeded, StartedAt: at},
	} {
		if err := s.AppendOperation(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	all, err := s.Operations(ctx, ports.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ID != "op-1" || all[1].ID != "op-2" {
		t.Fatalf("want op-1 (first written second) before op-2, newest first; got %+v", all)
	}
}

// LastRun orders by each operation's last record, which a resume moves and its
// start time does not (#600): op-1 started an hour before op-2 and was resumed
// after it.
func TestOperationsLastRunOrdersByTheLastRecord(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	base := time.Now()
	for _, rec := range []domain.OperationRecord{
		{ID: "op-1", Type: domain.OpTypeApply, Status: domain.StatusFailed, StartedAt: domain.NewTime(base)},
		{ID: "op-2", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted,
			StartedAt: domain.NewTime(base.Add(time.Hour))},
		{ID: "op-3", Type: domain.OpTypeBackup, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(base.Add(2 * time.Hour))},
		{ID: "op-1", Type: domain.OpTypeApply, Status: domain.StatusFailed, StartedAt: domain.NewTime(base)},
	} {
		if err := s.AppendOperation(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		filter ports.Filter
		want   []string
	}{
		{ports.Filter{}, []string{"op-3", "op-2", "op-1"}},
		{ports.Filter{LastRun: true}, []string{"op-1", "op-3", "op-2"}},
		{ports.Filter{LastRun: true, Type: domain.OpTypeRestore}, []string{"op-2"}},
		{ports.Filter{LastRun: true, Limit: 2}, []string{"op-1", "op-3"}},
	} {
		all, err := s.Operations(ctx, tc.filter)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, rec := range all {
			got = append(got, rec.ID)
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("%+v: got %v, want %v", tc.filter, got, tc.want)
		}
	}
}

func TestOperationsFilters(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	base := time.Now()
	records := []domain.OperationRecord{
		{ID: "op-1", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(base)},
		{ID: "op-2", Type: domain.OpTypeBackup, Status: domain.StatusFailed,
			StartedAt: domain.NewTime(base.Add(time.Minute))},
		{ID: "op-3", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
			StartedAt: domain.NewTime(base.Add(2 * time.Minute))},
	}
	for _, rec := range records {
		if err := s.AppendOperation(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	cases := map[string]struct {
		filter ports.Filter
		want   int
	}{
		"by id":                    {ports.Filter{ID: "op-2"}, 1},
		"by type":                  {ports.Filter{Type: domain.OpTypeUpdate}, 2},
		"by status":                {ports.Filter{Status: domain.StatusFailed}, 1},
		"limited":                  {ports.Filter{Limit: 2}, 2},
		"a filter nothing matches": {ports.Filter{ID: "op-never"}, 0},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := s.Operations(ctx, tc.filter)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tc.want {
				t.Errorf("got %d records, want %d: %+v", len(got), tc.want, got)
			}
			// Space past the end holds records the result does not
			// return, kept reachable for as long as the result is.
			if cap(got) != len(got) {
				t.Errorf("the result holds %d records and returns %d", cap(got), len(got))
			}
		})
	}
}

// TestUnfinishedOperationsIsWhatResumeActsOn.
func TestUnfinishedOperationsIsWhatResumeActsOn(t *testing.T) {
	s, _ := store(t)
	ctx := context.Background()

	base := time.Now()
	for _, rec := range []domain.OperationRecord{
		{ID: "done", Type: domain.OpTypeUpdate, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(base)},
		{ID: "stopped", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
			StartedAt: domain.NewTime(base.Add(time.Minute))},
		{ID: "needs-a-human", Type: domain.OpTypeUpdate,
			Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(base.Add(2 * time.Minute))},
		{ID: "compensated", Type: domain.OpTypeUpdate, Status: domain.StatusCompensated,
			StartedAt: domain.NewTime(base.Add(3 * time.Minute))},
	} {
		if err := s.AppendOperation(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}

	unfinished, err := s.UnfinishedOperations(ctx)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]bool{}
	for _, rec := range unfinished {
		got[rec.ID] = true
	}
	if !got["stopped"] {
		t.Error("an operation left running was not reported unfinished, so " +
			"--resume would find nothing after a crash")
	}
	if !got["needs-a-human"] {
		t.Error("an operation needing intervention was dropped, and doctor is " +
			"supposed to keep surfacing it until cleared")
	}
	if got["done"] || got["compensated"] {
		t.Errorf("a terminal operation was reported unfinished: %v", got)
	}
}

// TestAppendingToAJournalItCannotOpen is the fault-injection case: /var
// remounted read-only, or a full disk.
func TestAppendingToAJournalItCannotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	root := t.TempDir()
	s := state.New(domain.PathsUnder(root, "demo"))
	ctx := context.Background()

	// Create the manager directory, then make it unwritable.
	if err := s.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-1", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
	}); err != nil {
		t.Fatal(err)
	}

	managerDir := domain.PathsUnder(root, "demo").ManagerDir()
	journal := domain.PathsUnder(root, "demo").JournalFile()
	if err := os.Chmod(journal, 0o400); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(managerDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(managerDir, 0o750)
		_ = os.Chmod(journal, 0o640)
	})

	err := s.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-2", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
	})
	if err == nil {
		t.Fatal("a journal append succeeded against a read-only file, so a " +
			"machine with a full or remounted /var would report operations " +
			"as recorded when they were not")
	}
	if !strings.Contains(err.Error(), "journal") {
		t.Errorf("the failure does not name the journal: %v", err)
	}
}

// TestReadingAJournalItCannotOpen: an unreadable journal is reported, not
// treated as an empty history, which would make `--resume` skip a half-done
// operation.
func TestReadingAJournalItCannotOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}

	s, paths := store(t)
	ctx := context.Background()

	if err := s.AppendOperation(ctx, domain.OperationRecord{
		ID: "op-1", Type: domain.OpTypeUpdate, Status: domain.StatusRunning,
		StartedAt: domain.NewTime(time.Now()),
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(paths.JournalFile(), 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(paths.JournalFile(), 0o640) })

	_, err := s.Operations(ctx, ports.Filter{})
	if err == nil {
		t.Fatal("an unreadable journal was reported as an empty history")
	}
	if !errors.Is(err, os.ErrPermission) && !strings.Contains(err.Error(), "journal") {
		t.Errorf("the failure does not say what could not be read: %v", err)
	}
}
