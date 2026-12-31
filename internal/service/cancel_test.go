package service_test

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func (i *instance) cancel(t *testing.T, run int64) (status int, refusal string) {
	t.Helper()
	var a planAnswer
	status = i.api(t, "POST", fmt.Sprintf("/api/runs/%d/cancel", run), nil, &a)
	return status, a.Error
}

// leaveQueue cancels the backup that a plan waits for, and returns the run that records it.
func (i *instance) leaveQueue(t *testing.T, plan int) run {
	t.Helper()
	var a planAnswer
	if status := i.api(t, "DELETE", fmt.Sprintf("/api/plans/%d/queue", plan), nil, &a); status != 200 {
		t.Fatalf("leave the queue = %d %+v", status, a)
	}
	return i.run(t, a.ID)
}

func TestCancellingStopsRusticAndIsNeverRetried(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A", "B")
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	i.queue(t, 2)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	i.advance(t, c, 6*time.Minute)
	began := time.Now()
	if status, refusal := i.cancel(t, id); status != 202 {
		t.Fatalf("cancel = %d %s", status, refusal)
	}
	r := i.finish(t, id)
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("cancelling took %v", took)
	}
	if r.Result != "cancelled" || r.Snapshot != "" || r.RetryAt != nil || r.CancelledAt == nil || *r.CancelledAt != c.Now().Unix() || r.EndedAt == nil {
		t.Errorf("run = %+v, want it cancelled now and not tried again", r)
	}
	if r.Problem == nil || !strings.Contains(r.Problem.Text, "stored backups are not affected") {
		t.Errorf("problem = %+v", r.Problem)
	}
	// The next plan goes on. The one that was cancelled doesn't come back, also not after a restart.
	waitFor(t, "B to start", func() bool { return len(i.runsOf(t, 2)) == 1 })
	release()
	i.finish(t, id+1)
	if status, refusal := i.cancel(t, id); status != 409 || !strings.Contains(refusal, "already ended") {
		t.Errorf("cancel a run that ended = %d %q", status, refusal)
	}
	if status, _ := i.cancel(t, 99); status != 404 {
		t.Errorf("cancel a run that never was = %d", status)
	}
	i.expect(t, c, 2*time.Hour, 1, 1)
	i, _ = restart(t, s, o, c, time.Hour)
	if got := i.settle(t, 2); !slices.Equal(got, []int{1, 1}) || len(aws.sent()) != 0 {
		t.Errorf("runs = %v, emails = %+v, want nothing new", got, aws.sent())
	}
	if r := i.backUp(t, 1); r.Result != "succeeded" || r.Retry != 0 {
		t.Errorf("next run = %+v", r)
	}
}

// rustic may hang on a dead disk, so the order to stop has to outlive the process.
func TestAStopDuringACancelKeepsTheRunCancelled(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, "trap '' TERM\n"+wait, "A")
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	for range 2 { // pressing it twice does no harm
		if status, refusal := i.cancel(t, id); status != 202 {
			t.Fatalf("cancel = %d %s", status, refusal)
		}
	}
	if r := i.run(t, id); r.Result != "running" || r.CancelledAt == nil {
		t.Errorf("run while it stops = %+v", r)
	}
	if u, _ := i.follow(t)(); len(u.Running) != 1 || !u.Running[0].Cancelled {
		t.Errorf("live update while it stops = %+v", u.Running)
	}
	i, _ = restart(t, s, o, c, time.Minute)
	if r := i.run(t, id); r.Result != "cancelled" || r.EndedAt == nil || r.Problem == nil {
		t.Errorf("run after a restart = %+v", r)
	}
	if got := i.settle(t, 1); got[0] != 1 || len(aws.sent()) != 0 {
		t.Errorf("%v runs, emails = %+v", got, aws.sent())
	}
}

// Killed by a crash after the order to stop was saved, and before anything else was.
func TestACrashDuringACancelKeepsTheRunCancelled(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A")
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), fmt.Sprintf("UPDATE runs SET cancelled_at = %d", c.Now().Unix()))
	i = again(t, o)
	if r := i.run(t, id); r.Result != "cancelled" || r.EndedAt == nil || r.Problem == nil {
		t.Errorf("run after a crash = %+v", r)
	}
	if got := i.settle(t, 1); got[0] != 1 || len(aws.sent()) != 0 {
		t.Errorf("%v runs, emails = %+v", got, aws.sent())
	}
}

func TestACancelThatComesAfterTheSnapshotChangesNothing(t *testing.T) {
	t.Parallel()
	// The snapshot is made and reported, and rustic has not ended yet, or ended and Rusticle looks for the snapshot.
	for name, script := range map[string]string{
		"rustic still runs": `if [ $backup ]; then real "$@"; touch "$(dirname "$0")/made"; while [ -e "$(dirname "$0")/hold" ]; do sleep 0.02; done; exit 0; fi`,
		"it is looked for":  `case "$*" in *" snapshots "*) touch "$(dirname "$0")/made"; while [ -e "$(dirname "$0")/hold" ]; do sleep 0.02; done;; esac`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			i, l := alerting(t, startStandIn(t), newClock(), script, "A")
			release := l.hold(t)
			defer release()
			id := i.startRun(t, 1)
			waitFor(t, "the snapshot", func() bool { m, _ := filepath.Glob(filepath.Join(l.dir, "made")); return m != nil })
			if status, refusal := i.cancel(t, id); status != 202 {
				t.Fatalf("cancel = %d %s", status, refusal)
			}
			release()
			if r := i.finish(t, id); r.Result != "succeeded" || r.Snapshot == "" {
				t.Errorf("run = %+v, want the snapshot that exists", r)
			}
		})
	}
}

// Without its retries, the failure is final, so nobody should have to notice it by themselves.
func TestCancellingARetryAlertsAboutTheFailure(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, l := alerting(t, aws, c, script, "A", "B", "C")
	l.next(t, "break")
	i.backUp(t, 1)
	// The retry has no run yet, so there is nothing to cancel, and it stays.
	if status, refusal := i.cancel(t, 1); status != 409 || !strings.Contains(refusal, "already ended") {
		t.Errorf("cancel a failed run = %d %q", status, refusal)
	}
	release := l.hold(t)
	defer release()
	l.next(t, "hold work")
	i.advance(t, c, 5*time.Minute)
	waitFor(t, "the retry", func() bool { return len(i.runsOf(t, 1)) == 2 })
	if status, refusal := i.cancel(t, 2); status != 202 {
		t.Fatalf("cancel = %d %s", status, refusal)
	}
	if r := i.finish(t, 2); r.Result != "cancelled" || r.Retry != 1 {
		t.Errorf("retry = %+v", r)
	}
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if text := aws.sent()[0].text; !strings.Contains(text, "Run: 1\n") || !strings.Contains(text, "Result: failed") {
		t.Errorf("alert = %s, want it about the failure", text)
	}
	i.expect(t, c, 2*time.Hour, 1, 2)

	// The same for a retry whose time came while another backup ran.
	l.next(t, "break")
	i.backUp(t, 3)
	l.next(t, "hold work")
	i.startRun(t, 2)
	i.advance(t, c, 5*time.Minute)
	waitFor(t, "the retry to wait", func() bool { return i.plans(t)[2].QueuedAt != nil })
	if r := i.leaveQueue(t, 3); r.Result != "cancelled" || r.Retry != 1 || r.EndedAt == nil {
		t.Errorf("retry that waited = %+v", r)
	}
	waitFor(t, "the second alert", func() bool { return len(aws.sent()) == 2 })
	i.advance(t, c, 2*time.Hour)
	time.Sleep(1500 * time.Millisecond)
	if p := i.plans(t)[2]; p.QueuedAt != nil || p.Runs[1].RetryAt != nil {
		t.Errorf("plan = %+v, want the retry gone", p)
	}
}

func TestCancellingAQueuedBackupTakesItOutOfTheQueueForGood(t *testing.T) {
	t.Parallel()
	c := newClock() // Wednesday 03:04
	o, l, i, s := installed(t, t.TempDir(), c, wait, "ABC")
	release := l.hold(t)
	defer release()
	first := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	i.advance(t, c, 23*time.Hour) // past 02:00, so the schedule queued B and C
	waitFor(t, "the queue", func() bool { p := i.plans(t); return p[1].QueuedAt != nil && p[2].QueuedAt != nil })
	r := i.leaveQueue(t, 2)
	if r.Plan != 2 || r.Result != "cancelled" || r.StartedAt != c.Now().Unix() || r.EndedAt == nil || r.Problem == nil {
		t.Errorf("run = %+v", r)
	}
	if status := i.api(t, "DELETE", "/api/plans/2/queue", nil, nil); status != 409 {
		t.Errorf("leave a queue it is not in = %d", status)
	}
	if status := i.api(t, "DELETE", "/api/plans/9/queue", nil, nil); status != 409 {
		t.Errorf("a plan that never was = %d", status)
	}
	if r := i.run(t, first); r.Result != "running" {
		t.Errorf("the backup that runs = %+v", r)
	}
	i.advance(t, c, time.Minute)
	release()
	i.finish(t, first)
	waitFor(t, "C to run", func() bool { return len(i.runsOf(t, 3)) == 1 })
	// The one that was cancelled in between held up nobody.
	if r := i.finish(t, i.runsOf(t, 3)[0].ID); r.QueuedBehind != "A" {
		t.Errorf("C waited behind %q, want A", r.QueuedBehind)
	}
	i, _ = restart(t, s, o, c, time.Hour)
	if got := i.settle(t, 3); got[1] != 1 {
		t.Errorf("plans ran %v times, want the cancelled one not made up for", got)
	}
}

func TestACancelRightAfterAFailureStopsTheRetry(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, script, "A")
	release := l.hold(t)
	defer release()
	l.next(t, "hold break")
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	// While the failure can't be saved, the run still counts as running.
	unlock := lock(t, o)
	release()
	waitFor(t, "the failure", func() bool { return strings.Contains(i.log.String(), "failed, but this can't be saved") })
	unlock()
	// The first try may only find out that the database can be written again.
	waitFor(t, "the cancel to be saved", func() bool { status, _ := i.cancel(t, id); return status == 202 })
	if r := i.finish(t, id); r.Result != "failed" || r.RetryAt != nil {
		t.Errorf("run = %+v, want it failed and not tried again", r)
	}
	waitFor(t, "the alert about the failure", func() bool {
		return slices.ContainsFunc(aws.sent(), func(e email) bool { return strings.Contains(e.text, "Result: failed") })
	})
	i.expect(t, c, 2*time.Hour, 1, 1)
}
