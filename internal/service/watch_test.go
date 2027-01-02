package service_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// lock makes the config folder read-only, so that SQLite can read but not write. The container tests
// fill a real disk.
func lock(t *testing.T, o service.Options) (unlock func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root can write everywhere")
	}
	set := func(dir, file os.FileMode) {
		if err := os.Chmod(o.ConfigDir, dir); err != nil {
			t.Error(err)
		}
		if err := os.Chmod(filepath.Join(o.ConfigDir, "rusticle.db"), file); err != nil {
			t.Error(err)
		}
	}
	// Not in the middle of a write: SQLite could then not delete its journal, and without that it can't read either.
	db := openDB(t, filepath.Join(o.ConfigDir, "rusticle.db"))
	defer db.Close()
	if _, err := db.Exec("BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	set(0o500, 0o400)
	t.Cleanup(func() { set(0o700, 0o600) })
	return func() { set(0o700, 0o600) }
}

func (i *instance) health(t *testing.T) int {
	t.Helper()
	return i.send(t, "GET", "/api/health", nil).status
}

func TestNothingRunsWhileTheDatabaseCannotBeWrittenAndTheAlertIsSent(t *testing.T) {
	t.Parallel()
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, "", "A")
	i.setWebhook(t, hook.address)
	i.backUp(t, 1)
	ran := l.arguments(t)
	unlock := lock(t, o)
	if status := i.health(t); status != 200 {
		t.Fatalf("health before anything is written = %d", status)
	}
	hook.answer(500)
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 500 {
		t.Errorf("run = %d, want a refusal", status)
	}
	if status := i.health(t); status != 503 {
		t.Errorf("health = %d, want unhealthy", status)
	}
	if u, _ := i.follow(t)(); u.Status != "unhealthy" || !strings.Contains(u.Error, "can't be written") {
		t.Errorf("live update = %s %q", u.Status, u.Error)
	}
	waitFor(t, "the email", func() bool { return len(aws.sent()) == 1 && len(hook.alerts()) == 1 })
	if a := hook.alerts()[0]; a.Event != "database" || a.Install != "nas" || a.Run != 0 || a.Plan != "" || !strings.Contains(a.Text, "readonly") {
		t.Errorf("webhook = %+v", a)
	}
	if e := aws.sent()[0]; e.subject != "Rusticle: the database can't be written" || !strings.Contains(e.text, "stored backups are not affected") {
		t.Errorf("email = %+v", e)
	}
	waitFor(t, "the refusal under the bell", func() bool { return strings.Contains(i.attention(t), "Alerts by webhook fail") })

	// The alert that was refused is tried again. Nothing sends another one.
	hook.answer(200)
	i.advance(t, c, time.Minute)
	waitFor(t, "the webhook again", func() bool { return len(hook.alerts()) == 2 })
	for range 3 {
		i.advance(t, c, 20*time.Hour)
		i.api(t, "POST", "/api/plans/1/runs", nil, nil)
		time.Sleep(1500 * time.Millisecond)
	}
	if e, h := len(aws.sent()), len(hook.alerts()); e != 1 || h != 2 {
		t.Errorf("%d emails and %d posts, want nothing new about the same problem", e, h)
	}
	if got := l.arguments(t); got != ran {
		t.Errorf("rustic ran without a record: %s", strings.TrimPrefix(got, ran))
	}
	unlock()
	waitFor(t, "the service to notice", func() bool { return i.health(t) == 200 })
	if r := i.backUp(t, 1); r.Result != "succeeded" {
		t.Errorf("run afterwards = %+v", r)
	}
	if got := i.attention(t); strings.Contains(got, "Alerts by") {
		t.Errorf("under the bell = %s", got)
	}
}

func TestARunThatCannotBeSavedIsNotASuccessUntilItIs(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A")
	i.backUp(t, 1)
	for _, saved := range []bool{true, false} {
		sent := len(aws.sent())
		release := l.hold(t)
		id := i.startRun(t, 1)
		waitFor(t, "rustic to start", func() bool { return strings.Count(l.arguments(t), " backup ") == int(id) })
		unlock := lock(t, o)
		i.advance(t, c, 2*time.Hour)
		waitFor(t, "the alert during the run", func() bool { return len(aws.sent()) == sent+1 })
		if status := i.health(t); status != 503 {
			t.Errorf("health during the run = %d", status)
		}
		release()
		waitFor(t, "the end of the run", func() bool { return strings.Contains(i.log.String(), "succeeded, but this can't be saved") })
		if r := i.run(t, id); r.Result != "running" || r.Snapshot != "" {
			t.Errorf("run that can't be saved = %+v", r)
		}
		if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 409 {
			t.Errorf("another run = %d, want a refusal", status)
		}
		if saved {
			unlock()
			if r := i.finish(t, id); r.Result != "succeeded" || i.health(t) != 200 {
				t.Errorf("run once it can be saved = %+v", r)
			}
			continue
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		unlock()
		i = again(t, o)
		if r := i.run(t, id); r.Result != "interrupted" {
			t.Errorf("run that was never saved = %+v", r)
		}
	}
}

func TestTheServiceStartsWithADatabaseItCannotWriteAndSaysSo(t *testing.T) {
	t.Parallel()
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, s, o, l := launchAlerting(t, aws, c, wait, "A")
	i.setWebhook(t, hook.address)
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	unlock := lock(t, o)
	i = again(t, o)
	waitFor(t, "both alerts", func() bool { return len(aws.sent()) == 1 && len(hook.alerts()) == 1 })
	if a := hook.alerts()[0]; a.Event != "database" {
		t.Errorf("webhook = %+v", a)
	}
	if status := i.health(t); status != 503 {
		t.Errorf("health = %d", status)
	}
	if n := strings.Count(l.arguments(t), " backup "); n != 1 {
		t.Errorf("%d backups started, want none without a record", n-1)
	}
	unlock()
	release()
	waitFor(t, "the run that was cut off to run again", func() bool { return i.api(t, "GET", "/api/runs/2", nil, nil) == 200 })
	if r := i.finish(t, 2); r.Result != "succeeded" || i.run(t, 1).Result != "interrupted" || i.health(t) != 200 {
		t.Errorf("runs afterwards = %+v, %+v", i.run(t, 1), r)
	}
	waitFor(t, "the alert about the run", func() bool { return len(aws.sent()) == 2 })
}

func TestAlertsAreSentWithoutTheDatabaseFile(t *testing.T) {
	t.Parallel()
	aws, hook := startStandIn(t), startReceiver(t)
	i, _, o, l := launchAlerting(t, aws, newClock(), "", "A")
	i.setWebhook(t, hook.address)
	i.testAlert(t)
	for _, name := range []string{"rusticle.db", "encryption.key"} {
		if err := os.Remove(filepath.Join(o.ConfigDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status != 500 {
		t.Errorf("run = %d", status)
	}
	waitFor(t, "both alerts", func() bool { return len(aws.sent()) == 2 && len(hook.alerts()) == 2 })
	if a := hook.alerts()[1]; a.Event != "database" {
		t.Errorf("webhook = %+v", a)
	}
	if _, err := os.Stat(filepath.Join(l.dir, "arguments")); err == nil && strings.Contains(l.arguments(t), " backup ") {
		t.Error("rustic ran without a record")
	}
}

// hang waits without reading or writing anything, like a backup of a folder on a dead disk. The script
// wait doesn't do for this, because it starts programs all the time.
const hang = `if [ $backup ]; then read -r go <"$(dirname "$0")/pipe"; read -r go <"$(dirname "$0")/pipe"; fi`

func (l local) pipe(t *testing.T) (write func()) {
	t.Helper()
	path := filepath.Join(l.dir, "pipe")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.WriteFile(path, []byte("go\n"), 0o600); err != nil {
			t.Error(err)
		}
	}
}

// stalls says since when a run is stalled, after the schedule has looked at it.
func (i *instance) stalls(t *testing.T, run int64) *int64 {
	t.Helper()
	time.Sleep(1500 * time.Millisecond)
	return i.run(t, run).StalledSince
}

// If an upgrade of rustic changes what its log says about uploads, a healthy backup could look stalled, or a stalled
// one healthy. So this compares the counts from the real one with what the buckets got, for each kind of line.
func TestUploadsAreCountedFromRusticsLog(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	o := withSources(t, awsOptions(t.TempDir(), aws), "a/file")
	i, s := launch(t, o)
	t.Cleanup(func() { s.Close() })
	i.setUp(t)
	i.createPlan(t, plan{Name: "A", Folders: []string{o.SourceDir + "/a"}, StorageClass: "GLACIER", Schedule: &schedule{new(2), "02:00"}})
	// An empty file leaves only one pack to upload. With two, rustic may start on the second while it gives up because of
	// the first, and end before it logs that the second was refused too.
	file := filepath.Join(o.SourceDir, "a", "file")
	if err := os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	counted := func(what string) {
		t.Helper()
		var got, want [2]int64
		for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			want = [2]int64{0, int64(aws.dropped())}
			aws.set(func() {
				for _, data := range aws.stored {
					if len(data) > 0 { // the rest are folders
						want[0]++
					}
				}
			})
			got[0], got[1] = s.Uploads()
			if got == want {
				return
			}
		}
		t.Fatalf("%s: rustic's log names %d uploads that arrived and %d that failed, but the buckets say %d and %d. If rustic was upgraded, correct uploadArrived and uploadFailed.",
			what, got[0], got[1], want[0], want[1])
	}

	aws.set(func() { aws.stored, aws.drops = map[string][]byte{}, true })
	id := i.startRun(t, 1)
	waitFor(t, "an upload to fail", func() bool { return aws.dropped() > 0 })
	counted("tries that rustic repeats")
	aws.set(func() { aws.denies = true })
	// That it is not tried again shows that rustic's error is still known as a rejected key.
	if r := i.finish(t, id); r.Result != "failed" || r.RetryAt != nil {
		t.Fatalf("run = %+v", r)
	}
	counted("a try that rustic gives up")
	aws.set(func() { aws.drops = false })
	if err := os.WriteFile(file, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := i.finish(t, i.startRun(t, 1)); r.Result != "succeeded" {
		t.Fatalf("run = %+v", r)
	}
	counted("a backup that works")
}

// rustic's own retries read and write, so this runs the real one against buckets that refuse its data.
func TestABackupWhoseUploadsNeverArriveIsStalled(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	o := withSources(t, awsOptions(t.TempDir(), aws), "a/file")
	o.Now = c.Now
	i, s := launch(t, o)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	i.setUp(t)
	i.createPlan(t, plan{Name: "A", Folders: []string{o.SourceDir + "/a"}, StorageClass: "GLACIER", Schedule: &schedule{new(2), "02:00"}})
	aws.set(func() { aws.stored, aws.drops = map[string][]byte{}, true })
	id := i.startRun(t, 1)
	// rustic gives up after six tries, in about a minute. This needs four, and looks at each one before it moves the clock
	// on, because a late look would count as progress at the later time.
	anotherTry := func() {
		t.Helper()
		_, tries := s.Uploads()
		waitFor(t, "an upload to fail", func() bool { _, failed := s.Uploads(); return failed > tries })
		s.CheckProgress()
	}
	anotherTry() // is seen together with the uploads that arrived before it, so it doesn't count yet
	anotherTry()
	c.Advance(time.Minute)
	s.CheckProgress()
	if since := i.run(t, id).StalledSince; since != nil {
		t.Errorf("stalled since %d after a minute", *since)
	}
	for range 2 {
		c.Advance(20 * time.Minute)
		anotherTry()
	}
	c.Advance(20 * time.Minute)
	waitFor(t, "the stall", func() bool { return i.run(t, id).StalledSince != nil })
	waitFor(t, "the alert", func() bool { return len(aws.sent()) == 1 })
	if e := aws.sent()[0]; e.subject != "Rusticle: a backup makes no progress" || !strings.Contains(e.text, "None of its uploads") {
		t.Errorf("email = %+v", e)
	}
	aws.set(func() { aws.drops = false })
	if r := i.finish(t, id); r.Result != "succeeded" {
		t.Errorf("run = %+v", r)
	}
}

// A long look at files that didn't change uploads nothing, also after an upload that failed.
func TestAScanAfterAFailedUploadIsNotAStall(t *testing.T) {
	t.Parallel()
	aws, c := startStandIn(t), newClock()
	i, l := alerting(t, aws, c, `if [ $backup ]; then echo '2030-01-02T03:04:05Z [WARN] - Error Unexpected (temporary) at write => x, retrying Write (attempt 1)' >&3; fi
`+wait, "A")
	release := l.hold(t)
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	for range 4 {
		i.advance(t, c, 25*time.Minute)
		if since := i.stalls(t, id); since != nil {
			t.Fatalf("stalled since %d", *since)
		}
	}
	release()
	if r := i.finish(t, id); r.Result != "succeeded" || len(aws.sent()) != 0 {
		t.Errorf("run = %+v, emails = %+v", r, aws.sent())
	}
}

// What stops the database or a backup often stops the alerts too.
func TestAnAlertThatNobodyGotIsStillSentOnceTheProblemIsOver(t *testing.T) {
	t.Parallel()
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, _, o, l := launchAlerting(t, aws, c, hang, "A")
	i.setWebhook(t, hook.address)
	hear := func(what string, emails int, words string) {
		t.Helper()
		aws.set(func() { aws.refused = nil })
		i.advance(t, c, time.Hour)
		waitFor(t, "the email about "+what, func() bool { return len(aws.sent()) >= emails })
		i.advance(t, c, 2*time.Hour)
		time.Sleep(1500 * time.Millisecond)
		if e := aws.sent(); len(e) != emails || !strings.Contains(e[emails-1].subject, "over") || !strings.Contains(e[emails-1].text, words) {
			t.Fatalf("%s: emails = %+v, want %d, and the last one to say that it is over", what, e, emails)
		}
		if h := hook.alerts(); len(h) != emails || strings.Contains(h[emails-1].Title, "for a while") {
			t.Errorf("%s: posts = %+v, want only the one from when it began", what, h)
		}
		if got := i.attention(t); strings.Contains(got, "Alerts by") {
			t.Errorf("%s: under the bell = %s", what, got)
		}
		aws.set(func() { aws.refused = []string{"Publish"} })
	}

	aws.set(func() { aws.refused = []string{"Publish"} })
	unlock := lock(t, o)
	i.api(t, "POST", "/api/plans/1/runs", nil, nil)
	waitFor(t, "the post", func() bool { return len(hook.alerts()) == 1 })
	i.advance(t, c, 10*time.Hour)
	waitFor(t, "the refusal under the bell", func() bool { return strings.Contains(i.attention(t), "Alerts by email fail") })
	if got := i.attention(t); !strings.Contains(got, "Your stored backups are not affected") || strings.Contains(got, "Your backups") {
		t.Errorf("under the bell = %s", got)
	}
	unlock()
	waitFor(t, "the service to notice", func() bool { return i.health(t) == 200 })
	hear("the database", 1, "could not write to its database")

	if runtime.GOOS != "linux" {
		t.Skip("the image is Linux")
	}
	write := l.pipe(t)
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	time.Sleep(200 * time.Millisecond)
	i.advance(t, c, time.Minute)
	i.stalls(t, id)
	i.advance(t, c, 5*time.Hour)
	waitFor(t, "the second post", func() bool { return len(hook.alerts()) == 2 })
	write()
	i.advance(t, c, time.Minute)
	if since := i.stalls(t, id); since != nil {
		t.Errorf("stalled since %d", *since)
	}
	write()
	if r := i.finish(t, id); r.Result != "succeeded" {
		t.Errorf("run = %+v", r)
	}
	hear("the run", 2, "made no progress")
}

func TestABackupThatHangsSendsAnAlertAndGoesOn(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" {
		t.Skip("the image is Linux")
	}
	aws, hook, c := startStandIn(t), startReceiver(t), newClock()
	i, l := alerting(t, aws, c, hang, "A")
	i.setWebhook(t, hook.address)
	write := l.pipe(t)
	id := i.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.arguments(t), " backup ") })
	time.Sleep(200 * time.Millisecond)
	stalled := func(what string, want bool, since time.Time, alerts int) {
		t.Helper()
		time.Sleep(1500 * time.Millisecond)
		r := i.run(t, id)
		if r.Result != "running" || (r.StalledSince != nil) != want || want && *r.StalledSince != since.Unix() {
			t.Errorf("%s: run = %+v, want stalled = %v since %v", what, r, want, since)
		}
		if u, _ := i.follow(t)(); len(u.Running) != 1 || u.Running[0].Stalled != want {
			t.Errorf("%s: live update = %+v", what, u.Running)
		}
		if p := i.runsOf(t, 1)[0]; (p.StalledSince != nil) != want {
			t.Errorf("%s: run in the list = %+v", what, p)
		}
		waitFor(t, "the alerts: "+what, func() bool { return len(aws.sent()) >= alerts && len(hook.alerts()) >= alerts })
		if e, h := len(aws.sent()), len(hook.alerts()); e != alerts || h != alerts {
			t.Fatalf("%s: %d emails and %d posts, want %d", what, e, h, alerts)
		}
	}
	i.advance(t, c, time.Minute)
	stalled("at first", false, time.Time{}, 0)
	since := c.Now()
	i.advance(t, c, 59*time.Minute)
	stalled("before an hour", false, time.Time{}, 0)
	i.advance(t, c, time.Minute)
	stalled("after an hour", true, since, 1)
	if a := hook.alerts()[0]; a.Event != "stalled" || a.Plan != "A" || a.Run != id || a.Result != "" {
		t.Errorf("webhook = %+v", a)
	}
	if e := aws.sent()[0]; e.subject != "Rusticle: a backup makes no progress" || !strings.Contains(e.text, "Plan: A\n") {
		t.Errorf("email = %+v", e)
	}
	i.advance(t, c, 5*time.Hour)
	stalled("it is not repeated", true, since, 1)

	write()
	i.advance(t, c, time.Minute)
	stalled("it goes on", false, time.Time{}, 1)
	since = c.Now()
	i.advance(t, c, 2*time.Hour)
	stalled("it stops again within three days", true, since, 1)
	i.advance(t, c, 72*time.Hour)
	stalled("it is still stalled after three days", true, since, 2)

	write()
	if r := i.finish(t, id); r.Result != "succeeded" || r.StalledSince != nil {
		t.Errorf("run = %+v, want the run to end by itself", r)
	}
	if n := len(aws.sent()); n != 2 {
		t.Errorf("%d emails, want none about a backup that worked", n)
	}
}
