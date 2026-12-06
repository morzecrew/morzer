package lock_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

// Two concurrent mutating operations on one installation is the race the whole
// design assumes away, so this lock is the first step of every mutating
// command. What it has to get right is not just exclusion -- flock does that --
// but the refusal: "resource busy" is a useless thing to tell an operator, and
// a stale record pointing at a dead PID is worse than none.

// This package's tests run in parallel; the ones that exec a script they just
// wrote -- hooks, health's command prober -- deliberately do not. A fork in one
// goroutine inherits another's still-open write descriptor, and the exec that
// follows fails with ETXTBSY: a flake introduced by the parallelism rather than
// found by it.

func locker(t *testing.T) *lock.Locker {
	t.Helper()
	// A short poll: the waiting tests need a waiter that has certainly
	// retried, and the production half-second buys that in real seconds
	// every run without making the assertion any stronger.
	return lock.New(filepath.Join(t.TempDir(), "locks")).
		WithPollInterval(10 * time.Millisecond)
}

func owner(id string) ports.LockOwner {
	return ports.LockOwner{OperationID: id, Type: "update"}
}

// deadPID is the PID of a process that has exited. A fixed number is not one:
// PIDs run to /proc/sys/kernel/pid_max, 4194304 on a 64-bit Linux, so a
// number like 999999 can belong to a live process.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestALockIsExclusiveAndReleasable(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-1")})
	if err != nil {
		t.Fatalf("taking a free lock: %v", err)
	}

	if _, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-2")}); err == nil {
		t.Fatal("a second operation took a lock the first was holding")
	}

	// A different name is a different lock: `backup` and `deployment` are
	// separate, or a scheduled backup would block every update.
	other, err := l.Acquire(ctx, "backup", ports.LockOptions{Owner: owner("op-3")})
	if err != nil {
		t.Fatalf("an unrelated lock was blocked: %v", err)
	}
	if err := other(); err != nil {
		t.Fatal(err)
	}

	if err := release(); err != nil {
		t.Fatalf("releasing: %v", err)
	}

	again, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-4")})
	if err != nil {
		t.Fatalf("a released lock could not be retaken: %v", err)
	}
	if err := again(); err != nil {
		t.Fatal(err)
	}
}

// TestReleaseIsIdempotent: the release function is deferred, and some paths
// also call it explicitly. A second call must not report an error the caller
// would then log as a failure.
func TestReleaseIsIdempotent(t *testing.T) {
	t.Parallel()

	l := locker(t)
	release, err := l.Acquire(context.Background(), "deployment", ports.LockOptions{})
	if err != nil {
		t.Fatal(err)
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Errorf("a second release reported an error: %v", err)
	}
}

// The first lock on a machine creates the directories above the layout. On a
// Mac the user who runs Docker Desktop has to list each one on the way to a
// bind (RFC 0055 decision 16), so they are 0755 whatever the umask. The
// layout's own directories it creates are no wider than 0750 until init sets
// their modes. Not parallel: the umask is the process's.
func TestTheFirstLockLeavesTheDirectoriesAboveTheLayoutListable(t *testing.T) {
	for _, mask := range []int{0o022, 0o077} {
		t.Run(fmt.Sprintf("umask %04o", mask), func(t *testing.T) {
			defer syscall.Umask(syscall.Umask(mask))

			base := t.TempDir()
			before := perm(t, base)
			paths := domain.PathsUnder(filepath.Join(base, "root"), "demo")
			release, err := lock.ForLayout(paths).Acquire(context.Background(), "deployment", ports.LockOptions{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = release() }()

			if got := perm(t, base); got != before {
				t.Errorf("%s, which existed, went from %04o to %04o", base, before, got)
			}
			for path := filepath.Dir(paths.VarDir); path != base; path = filepath.Dir(path) {
				if got := perm(t, path); got != 0o755 {
					t.Errorf("%s: mode %04o, want 0755", path, got)
				}
			}
			for _, dir := range []string{paths.VarDir, paths.ManagerDir(), paths.LockDir()} {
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

// TestTheRefusalNamesWhoHoldsItAndForHowLong is the whole reason there is an
// owner sidecar at all.
func TestTheRefusalNamesWhoHoldsItAndForHowLong(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{
			OperationID: "op-abc123",
			Type:        "update",
			StartedAt:   domain.NewTime(time.Now().Add(-90 * time.Second)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	_, err = l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-second")})
	if err == nil {
		t.Fatal("the lock was granted twice")
	}

	de := domain.AsError(err)
	if de.Code != domain.CodeLocked {
		t.Errorf("code = %v, want the locked code: a script retrying on a busy "+
			"lock needs to tell it from a real failure", de.Code)
	}
	for _, want := range []string{"op-abc123", "update", strconv.Itoa(os.Getpid())} {
		if !strings.Contains(de.Message, want) {
			t.Errorf("the refusal drops %q, so the operator cannot go and look at "+
				"the process holding it:\n%s", want, de.Message)
		}
	}
	// "1m", not the exact seconds: the elapsed time is measured when the
	// refusal is built, so pinning it to the second would make this fail
	// whenever the machine was busy for an extra half-second.
	if !strings.Contains(de.Message, "running for 1m") {
		t.Errorf("the refusal does not say how long it has been held, which is "+
			"how an operator tells a hung operation from a busy one:\n%s", de.Message)
	}
	if !strings.Contains(de.Hint, "--wait") {
		t.Errorf("the hint does not offer the flag that would have avoided the "+
			"refusal: %q", de.Hint)
	}
}

// TestARefusalWithoutARecordStillSaysSomethingUseful. A holder that never
// wrote a sidecar -- an older manager, or one that crashed between flock and
// write -- must still produce an actionable message.
func TestARefusalWithoutARecordStillSaysSomethingUseful(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "locks")
	l := lock.New(dir)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	// Remove the sidecar behind the holder's back.
	if err := os.Remove(filepath.Join(dir, "deployment.owner.json")); err != nil {
		t.Fatal(err)
	}

	_, err = l.Acquire(ctx, "deployment", ports.LockOptions{})
	if err == nil {
		t.Fatal("the lock was granted twice")
	}
	de := domain.AsError(err)
	if de.Code != domain.CodeLocked {
		t.Errorf("code = %v, want the locked code", de.Code)
	}
	if !strings.Contains(de.Message, "another process") {
		t.Errorf("message %q says nothing at all", de.Message)
	}
	if !strings.Contains(de.Hint, "--wait") {
		t.Errorf("hint %q offers nothing", de.Hint)
	}
}

func TestOwnerOnALockNobodyHolds(t *testing.T) {
	t.Parallel()

	l := locker(t)

	got, found, err := l.Owner(context.Background(), "deployment")
	if err != nil {
		t.Fatalf("asking about a free lock failed: %v", err)
	}
	if found {
		t.Errorf("a lock nobody holds reported an owner: %+v", got)
	}
}

func TestOwnerReportsTheHolderWithoutTakingTheLock(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{OperationID: "op-xyz", Type: "backup"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	got, found, err := l.Owner(ctx, "deployment")
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("the holder was not reported, so `status` shows nothing while an " +
			"operation is running")
	}
	if got.OperationID != "op-xyz" || got.Type != "backup" {
		t.Errorf("owner = %+v, want the recorded operation", got)
	}
	if got.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d: the record has to be fillable in without "+
			"the caller supplying it", got.PID, os.Getpid())
	}
	if got.StartedAt.IsZero() {
		t.Error("no start time was recorded, so the refusal cannot say how long")
	}
	if got.Host == "" {
		t.Error("no host was recorded")
	}

	// Asking must not have disturbed the lock.
	if _, err := l.Acquire(ctx, "deployment", ports.LockOptions{}); err == nil {
		t.Error("Owner released the lock it was only supposed to look at")
	}
}

// TestAStaleRecordIsNotReportedAsAHolder is the case a SIGKILL leaves behind:
// the flock is gone with the process, the sidecar is not. Sending an operator
// after a PID that no longer exists is worse than saying nothing.
func TestAStaleRecordIsNotReportedAsAHolder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "locks")
	l := lock.New(dir)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-killed")})
	if err != nil {
		t.Fatal(err)
	}
	if err := release(); err != nil {
		t.Fatal(err)
	}

	// Put the record back, the way a killed process would have left it.
	record := fmt.Sprintf(`{"pid":%d,"operation_id":"op-killed","type":"update"}`, deadPID(t))
	if err := os.WriteFile(filepath.Join(dir, "deployment.owner.json"),
		[]byte(record), 0o640); err != nil {
		t.Fatal(err)
	}

	_, found, err := l.Owner(ctx, "deployment")
	if err != nil {
		t.Fatal(err)
	}
	if found {
		t.Error("a stale record was reported as a live holder, which sends the " +
			"operator after a PID that no longer exists")
	}

	// And the lock is genuinely takeable, record or no record.
	again, err := l.Acquire(ctx, "deployment", ports.LockOptions{})
	if err != nil {
		t.Fatalf("a lock whose holder was killed could not be retaken: %v", err)
	}
	_ = again()
}

// TestAnUnreadableRecordIsNotAFailure: diagnostics degrading is acceptable,
// an operation refusing to start because a sidecar is corrupt is not.
func TestAnUnreadableRecordIsNotAFailure(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "locks")
	l := lock.New(dir)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-1")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	if err := os.WriteFile(filepath.Join(dir, "deployment.owner.json"),
		[]byte("{this is not json"), 0o640); err != nil {
		t.Fatal(err)
	}

	_, found, err := l.Owner(ctx, "deployment")
	if err != nil {
		t.Errorf("a corrupt sidecar produced an error: %v", err)
	}
	if found {
		t.Error("a corrupt sidecar was decoded into an owner")
	}

	// The refusal still fires -- exclusion does not depend on the record.
	if _, err := l.Acquire(ctx, "deployment", ports.LockOptions{}); err == nil {
		t.Error("a corrupt sidecar let a second operation through")
	}
}

// TestAskingWhoHoldsTheLockDoesNotTakeIt.
//
// Owner used to answer by taking the real lock and releasing it again, which
// makes a reader an acquirer: `status --watch` probes every two seconds, and a
// mutating command whose non-waiting acquisition landed inside that window was
// refused by the thing that was only looking.
func TestAskingWhoHoldsTheLockDoesNotTakeIt(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	// A thousand probes, and an acquisition that must not lose to any of
	// them. The probe is fast, so the odds of overlap are high.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 1000; i++ {
			_, _, _ = l.Owner(ctx, "deployment")
		}
	}()

	for i := 0; i < 200; i++ {
		release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-1")})
		if err != nil {
			t.Fatalf("acquisition %d lost to a reader: %v", i, err)
		}
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}

// TestWaitingForALockSucceedsWhenItIsReleased is the --wait path.
func TestWaitingForALockSucceedsWhenItIsReleased(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-holder")})
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan error, 1)
	go func() {
		waitCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		second, err := l.Acquire(waitCtx, "deployment", ports.LockOptions{
			Wait: true, Owner: owner("op-waiter"),
		})
		if err == nil {
			_ = second()
		}
		done <- err
	}()

	// Long enough that the waiter has certainly polled several times at the
	// interval the fixture sets, and short enough not to be felt.
	time.Sleep(50 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("the waiter returned (%v) while the lock was still held, so what "+
			"follows would prove nothing about waiting", err)
	default:
	}

	if err := release(); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Errorf("--wait did not get the lock after it was released: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("--wait never returned after the lock was released")
	}
}

// TestWaitingIsInterruptible is what makes ctrl-c work while an operator is
// waiting behind a long update.
func TestWaitingIsInterruptible(t *testing.T) {
	t.Parallel()

	l := locker(t)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-holder")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	waitCtx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err = l.Acquire(waitCtx, "deployment", ports.LockOptions{Wait: true})
	if err == nil {
		t.Fatal("waiting returned a lock that was never free")
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("cancellation took %s, so ctrl-c does not work while waiting", elapsed)
	}

	de := domain.AsError(err)
	if de.Code != domain.CodeInterrupted {
		t.Errorf("code = %v, want interrupted: giving up on a lock is not the "+
			"same failure as being refused one, and a script reads the "+
			"difference", de.Code)
	}
}

// A cancelled context does not get a lock, even when the lock is free.
//
// The ordering is the whole of it. Every other cancellation test holds the lock
// first, so the waiter reaches its poll loop and the select there answers. This
// one leaves the lock free: the first attempt succeeds, and unless cancellation
// is checked *before* that attempt, a command the operator has already
// interrupted takes the deployment lock and proceeds to mutate the
// installation.
//
// `--wait` only. A non-waiting acquisition never consulted the context and
// still does not: it is one syscall that either succeeds or reports the holder,
// and there is nothing to interrupt.
func TestACancelledContextDoesNotGetAFreeLock(t *testing.T) {
	t.Parallel()

	l := locker(t)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Wait: true})
	if err == nil {
		_ = release()
		t.Fatal("a cancelled command took the deployment lock, which is how a " +
			"ctrl-c'd operation goes on to mutate an installation")
	}

	de := domain.AsError(err)
	if de.Code != domain.CodeInterrupted {
		t.Errorf("code = %v, want interrupted: the lock was free, so being "+
			"refused it would name the wrong reason", de.Code)
	}
}

// TestAcquireCreatesTheLockDirectory: the first mutating command on a fresh
// machine runs before anything has created it.
func TestAcquireCreatesTheLockDirectory(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "deep", "not", "created", "locks")
	l := lock.New(dir)

	release, err := l.Acquire(context.Background(), "deployment", ports.LockOptions{})
	if err != nil {
		t.Fatalf("the lock directory was not created: %v", err)
	}
	defer func() { _ = release() }()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o750 {
		t.Errorf("the lock directory is mode %04o, want 0750", got)
	}
}

// TestAcquireRefusesADirectoryItCannotCreate is the fault-injection case: a
// read-only parent, which is what a machine with a full or remounted /var
// looks like.
func TestAcquireRefusesADirectoryItCannotCreate(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so this proves nothing as root")
	}

	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	_, err := lock.New(filepath.Join(parent, "locks")).
		Acquire(context.Background(), "deployment", ports.LockOptions{})
	if err == nil {
		t.Fatal("a lock was taken in a directory that could not be created")
	}
}

// TestARecycledPIDIsNotTheHolder.
//
// The case the PID alone cannot answer. A holder killed with SIGKILL releases
// its flock and leaves its record; the kernel is then free to hand that PID to
// something unrelated, and `kill(pid, 0)` says "alive" about a process that
// never touched this deployment. `status` then reports the lock held, and the
// operator goes looking for -- or worse, kills -- an innocent process.
//
// Uses this test binary's own PID, which is genuinely alive: the only thing
// separating it from the recorded holder is the start time.
func TestARecycledPIDIsNotTheHolder(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "locks")
	l := lock.New(dir)
	ctx := context.Background()

	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}

	// A record naming a live PID, but a start time no live process can have:
	// one tick after boot on Linux, one microsecond after 1970 on darwin, so a
	// holder that started before this machine did is the record's way of
	// saying "not the same process".
	record := fmt.Sprintf(
		`{"pid":%d,"operation_id":"op-killed","type":"update","pid_start":1}`,
		os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, "deployment.owner.json"),
		[]byte(record), 0o640); err != nil {
		t.Fatal(err)
	}

	if _, found, err := l.Owner(ctx, "deployment"); err != nil {
		t.Fatal(err)
	} else if found {
		t.Error("a recycled PID was reported as the holder; the operator is " +
			"now looking at a process that has nothing to do with this lock")
	}

	// A record from before the field existed still falls back to the PID
	// alone, so an older lock file does not start reading as stale.
	legacy := fmt.Sprintf(
		`{"pid":%d,"operation_id":"op-live","type":"update"}`, os.Getpid())
	if err := os.WriteFile(filepath.Join(dir, "deployment.owner.json"),
		[]byte(legacy), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, found, err := l.Owner(ctx, "deployment"); err != nil {
		t.Fatal(err)
	} else if !found {
		t.Error("a record without a start time stopped being trusted, so " +
			"upgrading the manager would report every held lock as free")
	}
}

// A live holder records its own start time, and still reports as held.
func TestAGenuineHolderCarriesItsStartTime(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "locks")
	l := lock.New(dir)
	ctx := context.Background()

	release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-live")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()

	got, found, err := l.Owner(ctx, "deployment")
	if err != nil {
		t.Fatal(err)
	}
	if !found {
		t.Fatal("the lock this test is holding was not reported as held")
	}
	if got.PIDStart == 0 {
		t.Error("the holder recorded no start time, so a recycled PID would " +
			"still read as this operation")
	}
}

// TestTheHolderALockIsTakenFromIsNamedOnlyWhenProvedGone. What a holder killed
// with SIGKILL was running is what it left unfinished, and its record is the
// only word on it, so taking the lock over hands that record back, and Owner
// returns it beside held=false (#574). Only a record that proves its holder
// exited counts: a PID no process has, or one a later process now wears. Every
// doubt counts as alive, and a record naming no PID proves nothing.
func TestTheHolderALockIsTakenFromIsNamedOnlyWhenProvedGone(t *testing.T) {
	t.Parallel()

	dead := deadPID(t)
	for name, tc := range map[string]struct {
		record string
		gone   bool
	}{
		"a PID no process has":        {fmt.Sprintf(`{"pid":%d,"operation_id":"op-x","type":"task"}`, dead), true},
		"a PID a later process wears": {fmt.Sprintf(`{"pid":%d,"operation_id":"op-x","type":"task","pid_start":1}`, os.Getpid()), true},
		"a live PID":                  {fmt.Sprintf(`{"pid":%d,"operation_id":"op-x","type":"task"}`, os.Getpid()), false},
		"a PID on another host":       {fmt.Sprintf(`{"pid":%d,"operation_id":"op-x","type":"task","host":"elsewhere.invalid"}`, dead), false},
		"no PID":                      {`{"operation_id":"op-x","type":"task"}`, false},
		"a record that does not read": {`{"pid":`, false},
		"no record":                   {"", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "locks")
			l := lock.New(dir)
			ctx := context.Background()
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			if tc.record != "" {
				if err := os.WriteFile(filepath.Join(dir, "deployment.owner.json"), []byte(tc.record), 0o640); err != nil {
					t.Fatal(err)
				}
			}

			reported, held, err := l.Owner(ctx, "deployment")
			if err != nil {
				t.Fatal(err)
			}
			if tc.gone && (held || reported.OperationID != "op-x") {
				t.Errorf("Owner = %+v, held %v; want the gone holder's record, not held", reported, held)
			}
			if !tc.gone && !held && reported != (ports.LockOwner{}) {
				t.Errorf("Owner returned %+v for a holder not proved gone", reported)
			}

			untouched := ports.LockOwner{OperationID: "untouched"}
			abandoned := untouched
			release, err := l.Acquire(ctx, "deployment", ports.LockOptions{Owner: owner("op-next"), Abandoned: &abandoned})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = release() }()
			switch {
			case tc.gone && abandoned.OperationID != "op-x":
				t.Errorf("Abandoned = %+v; want the gone holder's record", abandoned)
			case !tc.gone && abandoned != untouched:
				t.Errorf("Abandoned = %+v for a holder not proved gone", abandoned)
			}
		})
	}
}
