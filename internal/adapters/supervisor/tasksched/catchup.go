package tasksched

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/supervisor/calendar"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Task Scheduler starts no run missed while the machine was off, since no task
// sets StartWhenAvailable, which would start every missed task at once. The
// manager's scheduled runs keep a stamp, and the start at boot has this adapter
// run each job whose schedule passed since, one at a time, as launchd's does
// (RFC 0079 §5.8, decisions 7, 25 and 28).
//
// ponytail: launchd's catch-up again over Task Scheduler's answers; one
// catch-up both use, behind what each reads, once a third supervisor needs it.

// persistent are the jobs a catch-up may start, with their stamps, in the order
// it runs them, and the ones it waits on: never the boot task, which is the one
// running it (decision 28).
func persistent() []struct{ job, stamp string } {
	return []struct{ job, stamp string }{
		{jobBackup, domain.StampBackup},
		{jobUpdate, domain.StampUpdate},
		{jobFleet, domain.StampFleet},
		{jobDoctor, domain.StampDoctor},
	}
}

type overdueJob struct {
	name, job, stamp string
	due              time.Time
}

// CatchUp starts each overdue job, and waits for it to exit before the next.
// Which jobs are overdue is read before any starts. A task an operator
// disabled is passed over; one that cannot be started, or whose end cannot be
// read, is reported, and the rest still run, though none while another may be
// running.
func (s *Supervisor) CatchUp(ctx context.Context, p ports.UnitParams) ([]string, error) {
	if s.underRoot {
		return nil, nil
	}
	jobs, err := s.jobs(p)
	if err != nil {
		return nil, err
	}
	calendars := make(map[string][]calendar.Interval, len(jobs))
	periods := make(map[string]time.Duration, len(jobs))
	for _, j := range jobs {
		calendars[j.name], periods[j.name] = j.calendar, j.every
	}

	var (
		overdue  []overdueJob
		problems []string
	)
	now := s.now()
	for _, c := range persistent() {
		name := TaskName(p.Product, c.job)
		times, wanted := calendars[name]
		if !wanted {
			continue
		}
		since, installed, err := s.lastRun(name, c.stamp)
		if err != nil {
			problems = append(problems, domain.AsError(err).Message)
			continue
		}
		due := calendar.Latest(times, now)
		if every := periods[name]; every > 0 {
			due = lastRepetition(every, now)
		}
		if installed && !due.IsZero() && due.After(since) {
			overdue = append(overdue, overdueJob{name, c.job, c.stamp, due})
		}
	}

	var ran []string
	for _, j := range overdue {
		started, err := s.catchUpOne(ctx, p.Product, j)
		if ctx.Err() != nil {
			return ran, ctx.Err()
		}
		if err != nil {
			problems = append(problems, domain.AsError(err).Message)
		}
		if started && err == nil {
			ran = append(ran, j.name)
		}
	}
	if len(problems) > 0 {
		return ran, domain.Internal(nil, "%s", strings.Join(problems, "; "))
	}
	return ran, nil
}

// catchUpOne runs one overdue job once none of the jobs a catch-up may start
// is running. One whose own run reached the engine meanwhile has nothing left
// to catch up, and one an operator disabled meanwhile stays off. It reports
// whether this pass started the job.
func (s *Supervisor) catchUpOne(ctx context.Context, product string, j overdueJob) (bool, error) {
	if err := s.waitIdle(ctx, product); err != nil {
		return false, err
	}
	t, _, ok, err := s.stored(j.name)
	if err != nil || !ok || !t.enabled() {
		return false, err
	}
	if covered, err := s.covers(j); err != nil || covered {
		return false, err
	}
	started, err := s.runOnce(ctx, product, j)
	if err != nil {
		return started, err
	}
	if covered, err := s.covers(j); err != nil || !covered {
		if err == nil {
			err = domain.Internal(nil, "%s ran and left its stamp as it was, so it is still due", j.name)
		}
		return started, err
	}
	return started, nil
}

// covers is whether the job's stamp is at or after the time it was due.
func (s *Supervisor) covers(j overdueJob) (bool, error) {
	at, ok, err := s.stampedAt(j.stamp)
	return ok && !j.due.After(at), err
}

// lastRun is when a job's run last reached the engine: its stamp, or, before
// its first, when its task was registered. A job with no task is not installed.
func (s *Supervisor) lastRun(name, stamp string) (time.Time, bool, error) {
	info, err := os.Stat(s.storePath(name))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return time.Time{}, false, nil
	case err != nil:
		return time.Time{}, false, domain.Internal(err, "cannot read task %s", name)
	}
	if at, ok, err := s.stampedAt(stamp); err != nil || ok {
		return at, ok, err
	}
	return info.ModTime(), true, nil
}

// stampedAt is a stamp's time, and false when there is none. One that cannot
// be read is an error, not an absence.
func (s *Supervisor) stampedAt(stamp string) (time.Time, bool, error) {
	switch info, err := os.Stat(s.stamp(stamp)); {
	case err == nil:
		return info.ModTime(), true, nil
	case errors.Is(err, fs.ErrNotExist):
		return time.Time{}, false, nil
	default:
		return time.Time{}, false, domain.Internal(err, "cannot read the stamp of the scheduled %s", stamp)
	}
}

// waitIdle waits until one look finds none of the jobs a catch-up may start
// running. A state that cannot be read may be running, so it is an error, and
// nothing is started while it lasts (decision 25).
func (s *Supervisor) waitIdle(ctx context.Context, product string) error {
	for {
		all, err := s.states(ctx, product)
		if err != nil {
			return err
		}
		busy := false
		for _, c := range persistent() {
			if st, ok := all[c.job]; ok && st.State == stateRunning {
				busy = true
				break
			}
		}
		if !busy {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.poll):
		}
	}
}

// runOnce starts a task and waits until Task Scheduler has run it once more
// and it no longer runs: its last run time changes when it starts. One already
// running is waited for. A run has no time limit; Task Scheduler has
// startBudget to start it. It reports whether it started the job.
func (s *Supervisor) runOnce(ctx context.Context, product string, j overdueJob) (bool, error) {
	all, err := s.states(ctx, product)
	if err != nil {
		return false, err
	}
	before, listed := all[j.job]
	if !listed {
		return false, domain.Internal(nil, "Task Scheduler does not list %s", j.name)
	}
	started := before.State != stateRunning
	if started {
		if err := s.Start(ctx, j.name); err != nil {
			return true, err
		}
	}
	since := s.now()
	for {
		select {
		case <-ctx.Done():
			return started, ctx.Err()
		case <-time.After(s.poll):
		}
		all, err := s.states(ctx, product)
		if err != nil {
			return started, err
		}
		st, ok := all[j.job]
		switch {
		case !ok:
			return started, domain.Internal(nil, "Task Scheduler no longer has %s", j.name)
		case st.State == stateRunning:
			continue
		case !started || st.LastRun != before.LastRun:
			return started, nil
		case s.now().Sub(since) > s.startBudget:
			return started, domain.Internal(nil, "Task Scheduler did not start %s within %s", j.name, s.startBudget)
		}
	}
}
