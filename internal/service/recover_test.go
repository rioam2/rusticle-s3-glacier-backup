package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// runsOf returns a plan's latest runs, newest first.
func (i *instance) runsOf(t *testing.T, plan int) []run {
	t.Helper()
	return i.plans(t)[plan-1].Runs
}

func TestAnInterruptedBackupSendsAnAlertAndRunsAgain(t *testing.T) {
	t.Parallel()
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A", "B", "C")
	i.setWebhook(t, hook.address)
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.queue(t, 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c.Advance(10 * time.Minute)
	i = again(t, o)
	if r := i.run(t, 1); r.Result != "interrupted" || !strings.Contains(r.Problem.Text, "queued the plan again") {
		t.Errorf("run that was cut off = %+v", r)
	}
	// It goes to the end of the queue, so a backup that always stops Rusticle doesn't hold up the others.
	if u, _ := i.follow(t)(); len(u.Running) != 1 || u.Running[0].Name != "B" || !slices.Equal(u.Queued, []int64{1}) {
		t.Errorf("after the start = %+v, %v, want B running and A queued", u.Running, u.Queued)
	}
	waitFor(t, "both alerts", func() bool { return len(aws.sent()) == 1 && len(hook.alerts()) == 1 })
	if a := hook.alerts()[0]; a.Event != "run" || a.Result != "interrupted" || a.Run != 1 || a.Plan != "A" || a.Time != "2030-01-02T03:14:05Z" {
		t.Errorf("webhook = %+v", a)
	}
	if e := aws.sent()[0]; e.subject != "Rusticle: a backup was interrupted" || !strings.Contains(e.text, "Result: interrupted") {
		t.Errorf("email = %+v", e)
	}
	release()
	i.finish(t, 2)
	waitFor(t, "A to run again", func() bool { return len(i.runsOf(t, 1)) == 2 })
	if r := i.finish(t, 3); r.Plan != 1 || r.Result != "succeeded" {
		t.Errorf("catch-up = %+v", r)
	}
	if n := len(i.runsOf(t, 3)); n != 0 {
		t.Errorf("a plan that missed nothing ran %d times", n)
	}
}

// Without this, a backup that makes the container run out of memory sends an alert with each restart.
func TestInterruptionsWithoutABackupBetweenThemSendOneAlert(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A")
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	for range 3 {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		i, s = launch(t, o)
		i.send(t, "POST", "/api/session", body{"password": password})
		waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	}
	release()
	i.finish(t, 4)
	if r := i.startRun(t, 1); r != 5 {
		t.Fatalf("run %d, and this test needs 5", r)
	}
	i.finish(t, 5)
	// After a good backup, it is a new problem.
	defer l.hold(t)()
	i.startRun(t, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again(t, o)
	waitFor(t, "the second alert", func() bool { return len(aws.sent()) == 2 })
	for n, want := range []int{1, 6} {
		if text := aws.sent()[n].text; !strings.Contains(text, fmt.Sprintf("Run: %d\n", want)) {
			t.Errorf("alert %d = %s, want run %d", n, text, want)
		}
	}
}

func TestADisabledPlanIsNotRunAgainAfterAnInterruption(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	i, s, o, l := launchAlerting(t, aws, newClock(), wait, "A")
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.edit(t, 1, map[string]bool{"enabled": false})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i = again(t, o)
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if r := i.run(t, 1); r.Result != "interrupted" || !strings.Contains(r.Problem.Text, "disabled") {
		t.Errorf("run = %+v", r)
	}
	if u, _ := i.follow(t)(); len(u.Running) != 0 || len(u.Queued) != 0 {
		t.Errorf("a disabled plan runs: %+v, %v", u.Running, u.Queued)
	}
}

// restart stops a service, lets time pass and starts it again.
func restart(t *testing.T, s *service.Service, o service.Options, c *clock, after time.Duration) (*instance, *service.Service) {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	c.Advance(after)
	i, s := launch(t, o)
	t.Cleanup(func() { s.Close() })
	i.send(t, "POST", "/api/session", body{"password": password})
	return i, s
}

// settle waits until nothing runs or is queued, and returns how many runs each plan has.
func (i *instance) settle(t *testing.T, plans int) (runs []int) {
	t.Helper()
	time.Sleep(1500 * time.Millisecond) // for the schedule to look at the clock
	waitFor(t, "the queue to empty", func() bool { u, _ := i.follow(t)(); return len(u.Running)+len(u.Queued) == 0 })
	for n := range plans {
		runs = append(runs, len(i.runsOf(t, n+1)))
	}
	return runs
}

func TestBackupsMissedWhileRusticleWasStoppedRunOnce(t *testing.T) {
	t.Parallel()
	c := newClock() // Wednesday 2 January 2030, 03:04
	o, _, i, s := installed(t, t.TempDir(), c, "", "ABCDE")
	i.backUp(t, 1)
	i.edit(t, 3, map[string]any{"schedule": schedule{new(0), "02:00"}}) // Sundays
	i.edit(t, 4, map[string]bool{"enabled": false})
	want := func(what string, want ...int) {
		t.Helper()
		if got := i.settle(t, 5); !slices.Equal(got, want) {
			t.Fatalf("%s: plans ran %v times, want %v", what, got, want)
		}
	}
	i, s = restart(t, s, o, c, 20*time.Hour)
	want("nothing was missed yet", 1, 0, 0, 0, 0)
	i, s = restart(t, s, o, c, 50*time.Hour) // Saturday 01:04
	want("two nights were missed", 2, 1, 0, 0, 1)
	i, s = restart(t, s, o, c, time.Minute)
	want("it was made up for", 2, 1, 0, 0, 1)
	i, s = restart(t, s, o, c, 0)
	i.edit(t, 1, map[string]any{"schedule": schedule{nil, "01:00"}})
	i.edit(t, 4, map[string]bool{"enabled": true})
	i, s = restart(t, s, o, c, time.Minute)
	want("a new schedule and a plan that is enabled again missed nothing", 2, 1, 0, 0, 1)
	i, _ = restart(t, s, o, c, 26*time.Hour) // Sunday 03:06
	want("each plan missed one", 3, 2, 1, 1, 2)
}

// A plan that is cut off, already queued and past its time still runs only once.
func TestAPlanIsMadeUpForOnceWhateverTheReasons(t *testing.T) {
	t.Parallel()
	c := newClock()
	o, l, i, s := installed(t, t.TempDir(), c, wait, "AB")
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.queue(t, 2)
	i, _ = restart(t, s, o, c, 72*time.Hour)
	release()
	if got := i.settle(t, 2); !slices.Equal(got, []int{2, 1}) {
		t.Errorf("plans ran %v times, want the interrupted run and one for each plan", got)
	}
}

// A backup that ran through its plan's next time isn't followed by another one after a restart either.
func TestATimeThatPassedDuringALongBackupIsNotMissed(t *testing.T) {
	t.Parallel()
	c := newClock()
	o, l, i, s := installed(t, t.TempDir(), c, wait, "A")
	release := l.hold(t)
	id := i.startRun(t, 1)
	i.advance(t, c, 30*time.Hour)
	release()
	i.finish(t, id)
	i, _ = restart(t, s, o, c, time.Hour)
	if got := i.settle(t, 1); got[0] != 1 {
		t.Errorf("the plan ran %d times, want once", got[0])
	}
}

// expect moves the clock and waits for the plan's next run, or makes sure that there is none.
func (i *instance) expect(t *testing.T, c *clock, after time.Duration, plan, runs int) (latest run) {
	t.Helper()
	i.advance(t, c, after)
	if got := i.settle(t, plan); got[plan-1] != runs {
		t.Fatalf("%v later, plan %d ran %d times, want %d", after, plan, got[plan-1], runs)
	}
	return i.runsOf(t, plan)[0]
}

func TestAFailedBackupIsRetriedAndAlertsOnlyWhenNoRetryRemains(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, l := alerting(t, aws, c, script, "A", "B")
	l.next(t, "break")
	r := i.backUp(t, 1)
	for n, delay := range []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour} {
		if r.Result != "failed" || r.Problem == nil || r.Retry != n || r.RetryAt == nil || *r.RetryAt != c.Now().Add(delay).Unix() {
			t.Fatalf("run %d = %+v, want a failure that shows at once and a retry in %v", n+1, r, delay)
		}
		i.expect(t, c, delay-time.Minute, 1, n+1)
		r = i.expect(t, c, time.Minute, 1, n+2)
		if before := i.run(t, r.ID-1); before.RetryAt != nil {
			t.Errorf("run %d still waits for its retry: %+v", before.ID, before)
		}
	}
	if r.Result != "failed" || r.Retry != 3 || r.RetryAt != nil {
		t.Errorf("last run = %+v, want no retry after it", r)
	}
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if text := aws.sent()[0].text; !strings.Contains(text, "Run: 4\n") || !strings.Contains(text, "tried 4 times") {
		t.Errorf("alert = %s, want it about the last run", text)
	}
	i.expect(t, c, 24*time.Hour, 1, 4)

	// A retry that works needs no alert, and the next failure starts counting again.
	l.next(t, "break")
	i.backUp(t, 2)
	l.next(t, "work")
	if r := i.expect(t, c, 5*time.Minute, 2, 2); r.Result != "succeeded" || r.Retry != 1 {
		t.Errorf("retry = %+v", r)
	}
	l.next(t, "break")
	if r := i.backUp(t, 2); r.Retry != 0 || r.RetryAt == nil {
		t.Errorf("next failure = %+v", r)
	}
	if n := len(aws.sent()); n != 1 {
		t.Errorf("%d alerts, want none while retries remain", n)
	}
}

func TestFailuresThatARetryCannotFixAlertAtOnce(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, script, "A", "B", "C", "D")
	if err := os.RemoveAll(filepath.Join(o.SourceDir, "D")); err != nil {
		t.Fatal(err)
	}
	for n, do := range []string{"fail open-denied", "fail upload-denied", "fail upload-wrong-key", "work"} {
		l.next(t, do)
		if r := i.backUp(t, int64(n+1)); r.Result != "failed" || r.RetryAt != nil {
			t.Errorf("%s = %+v, want a failure without a retry", do, r)
		}
		waitFor(t, "the alert", func() bool { return len(aws.sent()) == n+1 })
	}
	l.next(t, "work")
	i.advance(t, c, 2*time.Hour)
	if got := i.settle(t, 4); !slices.Equal(got, []int{1, 1, 1, 1}) {
		t.Errorf("plans ran %v times, want once each", got)
	}
}

func TestARetryThatWaitsSurvivesARestartAndAnEdit(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, script, "A", "B")
	l.next(t, "break")
	i.backUp(t, 1)
	i, s = restart(t, s, o, c, time.Minute)
	i.expect(t, c, 0, 1, 1)
	i.edit(t, 1, map[string]string{"name": "Edited"})
	r := i.expect(t, c, 4*time.Minute, 1, 2)
	if r.Retry != 1 || r.Settings.Name != "Edited" {
		t.Errorf("retry = %+v, want the settings from now", r)
	}
	// Its time passes while Rusticle is stopped.
	i, _ = restart(t, s, o, c, 10*24*time.Hour)
	if r := i.expect(t, c, 0, 1, 3); r.Retry != 2 {
		t.Errorf("retry after a restart = %+v", r)
	}
	if len(aws.sent()) != 0 {
		t.Errorf("alerts while retries remain: %+v", aws.sent())
	}
}

// Whatever starts the plan before its retry is that retry. Otherwise, a new count each time could keep the alert back for good.
func TestARunBeforeTheRetryTakesItsPlace(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock() // 03:04
	i, l := alerting(t, aws, c, script, "A")
	l.next(t, "break")
	i.backUp(t, 1)
	i.edit(t, 1, map[string]any{"schedule": schedule{nil, "03:06"}})
	if r := i.expect(t, c, 2*time.Minute, 1, 2); r.Retry != 1 {
		t.Errorf("scheduled run = %+v", r)
	}
	if r := i.backUp(t, 1); r.Retry != 2 {
		t.Errorf("run by hand = %+v", r)
	}
	if r := i.backUp(t, 1); r.Retry != 3 || r.RetryAt != nil {
		t.Errorf("second run by hand = %+v", r)
	}
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	i.expect(t, c, 2*time.Hour, 1, 4)
}

func TestAPlanThatIsDisabledOrDeletedIsNotRetriedAndAlerts(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, script, "A", "B")
	l.next(t, "break")
	i.backUp(t, 1)
	i.edit(t, 1, map[string]bool{"enabled": false})
	waitFor(t, "the alert about the disabled plan", func() bool { return len(aws.sent()) == 1 })
	i.edit(t, 1, map[string]bool{"enabled": true})
	i.expect(t, c, 2*time.Hour, 1, 1)

	// Disabled while it runs.
	release := l.hold(t)
	l.next(t, "hold break")
	id := i.startRun(t, 1)
	i.edit(t, 1, map[string]bool{"enabled": false})
	release()
	if r := i.finish(t, id); r.Result != "failed" || r.RetryAt != nil {
		t.Errorf("run of a plan that was disabled meanwhile = %+v", r)
	}

	l.next(t, "break")
	i.backUp(t, 2)
	db := openDB(t, filepath.Join(o.ConfigDir, "rusticle.db")+"?_busy_timeout=5000")
	defer db.Close()
	if _, err := db.Exec("DELETE FROM plans WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if id := i.createPlan(t, plan{Name: "New", Folders: []string{o.SourceDir + "/B"}, StorageClass: "GLACIER", Schedule: &schedule{new(2), "02:00"}}); id != 2 {
		t.Fatalf("new plan = %d, and this test needs 2", id)
	}
	i.advance(t, c, 2*time.Hour)
	if got := i.settle(t, 2); got[1] != 1 {
		t.Errorf("the new plan ran for the deleted one: %v", got)
	}
}

// The clock was years ahead when the backup failed.
func TestARetryDoesNotWaitForAClockThatWasWrong(t *testing.T) {
	t.Parallel()
	c := newClock()
	i, l := alerting(t, startStandIn(t), c, script, "A")
	l.next(t, "break")
	i.backUp(t, 1)
	i.expect(t, c, -365*24*time.Hour, 1, 2)
}

func TestARefusedAlertIsSentAgainUntilItIsAccepted(t *testing.T) {
	t.Parallel()
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, s, o, _ := launchAlerting(t, aws, c, failing, "A", "B")
	i.setWebhook(t, hook.address)
	hook.answer(500)
	aws.set(func() { aws.refused = []string{"Publish"} })
	i.backUp(t, 1)
	tried := func(what string, emails, posts int) {
		t.Helper()
		time.Sleep(1500 * time.Millisecond)
		waitFor(t, "alerts: "+what, func() bool { return len(aws.sent()) >= emails && len(hook.alerts()) >= posts })
		if e, p := len(aws.sent()), len(hook.alerts()); e != emails || p != posts {
			t.Fatalf("%s: %d emails and %d posts, want %d and %d", what, e, p, emails, posts)
		}
	}
	tried("at once", 0, 1)
	i.advance(t, c, 50*time.Second)
	tried("too early", 0, 1)
	aws.set(func() { aws.refused = nil })
	i.advance(t, c, 10*time.Second)
	tried("a minute later, only the email is accepted", 1, 2)
	i.advance(t, c, 5*time.Minute)
	tried("only the webhook gets it again", 1, 3)
	if a := i.alerts(t); a.Webhook.Failures != 1 || a.Webhook.LastFailure.At != c.Now().Unix() || !strings.Contains(i.attention(t), "tries again by itself") {
		t.Errorf("webhook = %+v, under the bell = %s", a.Webhook, i.attention(t))
	}
	i, _ = restart(t, s, o, c, 0)
	tried("a restart tries at once", 1, 4)
	hook.answer(200)
	i.backUp(t, 2) // which doesn't wait for the other alert
	tried("another alert", 2, 5)
	i.advance(t, c, time.Minute)
	tried("accepted at last", 2, 6)
	if a := hook.alerts()[5]; a.Run != 1 {
		t.Errorf("last alert = %+v, want the one that was refused", a)
	}
	i.advance(t, c, time.Hour)
	tried("nothing is left", 2, 6)
	if a := i.alerts(t); a.Webhook.Failures != 0 {
		t.Errorf("webhook = %+v", a.Webhook)
	}
}

func TestAnAlertThatIsNeverAcceptedIsGivenUp(t *testing.T) {
	t.Parallel()
	hook, c := startReceiver(t), newClock()
	i, _ := alerting(t, startStandIn(t), c, failing, "A")
	i.setWebhook(t, hook.address)
	hook.answer(500)
	i.backUp(t, 1)
	for n, after := range []time.Duration{0, time.Hour, 72 * time.Hour} {
		i.advance(t, c, after)
		waitFor(t, "another try", func() bool { return len(hook.alerts()) == n+1 })
		time.Sleep(200 * time.Millisecond) // for the answer to be handled
	}
	i.advance(t, c, 48*time.Hour)
	time.Sleep(2500 * time.Millisecond)
	if n := len(hook.alerts()); n != 3 {
		t.Errorf("%d tries, want none after 3 days", n)
	}
	if a := i.alerts(t); a.Webhook.Failures != 1 {
		t.Errorf("webhook = %+v, want the failure to stay visible", a.Webhook)
	}
}

// A retry that is cut off has not been answered yet, so it is made again. It doesn't start a new count.
func TestAnInterruptionKeepsTheRetryCount(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, script, "A")
	l.next(t, "break")
	i.backUp(t, 1)
	if r := i.backUp(t, 1); r.Retry != 1 {
		t.Fatalf("first retry = %+v", r)
	}
	release := l.hold(t)
	defer release()
	l.next(t, "hold break")
	if r := i.run(t, i.startRun(t, 1)); r.Retry != 2 {
		t.Fatalf("second retry = %+v", r)
	}
	i, _ = restart(t, s, o, c, time.Minute)
	release()
	if r := i.finish(t, 4); r.Result != "failed" || r.Retry != 2 || r.RetryAt == nil {
		t.Errorf("run after the interruption = %+v, want the second retry again", r)
	}
	if r := i.backUp(t, 1); r.Retry != 3 || r.RetryAt != nil {
		t.Errorf("last run = %+v, want no retry left", r)
	}
}

func TestBackupsMissedBeforeAnUpgradeAreMadeUpFor(t *testing.T) {
	t.Parallel()
	c := newClock()
	c.Advance(-10 * 365 * 24 * time.Hour) // the migration uses the real clock, which has to be later
	o, _, i, s := installed(t, t.TempDir(), c, "", "A")
	i.backUp(t, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(o.ConfigDir, "rusticle.db"), undoRecovery+"PRAGMA user_version = 7")
	c.Advance(50 * time.Hour)
	i = again(t, o)
	if got := i.settle(t, 1); got[0] != 2 {
		t.Errorf("the plan ran %d times, want the one it missed too", got[0])
	}
}

// Some computers start in 1970 and learn the time from the network a little later.
func TestAClockThatIsSetAfterTheStartMissesNothing(t *testing.T) {
	t.Parallel()
	c := newClock()
	o, _, i, s := installed(t, t.TempDir(), c, "", "A")
	i.backUp(t, 1)
	i, _ = restart(t, s, o, c, -time.Duration(c.Now().Unix())*time.Second)
	if got := i.settle(t, 1); got[0] != 1 {
		t.Errorf("the plan ran %d times in 1970", got[0])
	}
	if got := i.expect(t, c, time.Duration(newClock().Now().Unix()+3600)*time.Second, 1, 1); got.ID != 1 {
		t.Errorf("latest run = %+v", got)
	}
}
