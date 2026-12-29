package service_test

import (
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

// Plans made before schedules existed become nightly ones, and keep everything else.
func TestPlansFromBeforeSchedulesBecomeNightly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o := withSources(t, awsOptions(dir, startStandIn(t)), "a/file")
	o, _ = withRepository(t, o, "") // the clock is years ahead of the upgrade, so the plan runs at once
	i, s := launch(t, o)
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	folder := filepath.Join(o.SourceDir, "a")
	i.createPlan(t, plan{Name: "Old", Folders: []string{folder}, Exclusions: []string{"*.tmp"}, StorageClass: "GLACIER"})
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(dir, "rusticle.db"), undoAlerts+`DROP TRIGGER keep_running_plans; DROP TRIGGER deleted_plans_leave_queue; DROP TABLE queue;
		ALTER TABLE plans DROP COLUMN schedule_day; ALTER TABLE plans DROP COLUMN schedule_time; ALTER TABLE plans DROP COLUMN enabled;
		ALTER TABLE runs DROP COLUMN queued_at;
		PRAGMA user_version = 5`)
	i = start(t, o)
	i.send(t, "POST", "/api/session", body{"password": password})
	p := i.plans(t)[0]
	if p.Name != "Old" || p.Folders[0] != folder || p.Exclusions[0] != "*.tmp" || p.StorageClass != "GLACIER" {
		t.Errorf("plan = %+v, want its settings kept", p)
	}
	if p.Schedule == nil || *p.Schedule != (schedule{Time: "02:00"}) || p.Enabled == nil || !*p.Enabled {
		t.Errorf("schedule = %+v, enabled = %v, want every night at 02:00", p.Schedule, p.Enabled)
	}
}

func TestNewPlansAreNightlyAndEditsKeepTheSchedule(t *testing.T) {
	t.Parallel()
	o := withSources(t, awsOptions(t.TempDir(), startStandIn(t)), "a/file")
	i := ready(t, o)
	p := plan{Name: "A", Folders: []string{filepath.Join(o.SourceDir, "a")}, StorageClass: "GLACIER"}
	i.createPlan(t, p)
	// The clock says Wednesday 2 January 2030, 03:04 UTC.
	want := func(what string, day *int, clock string, enabled bool, next string) {
		t.Helper()
		got := i.plans(t)[0]
		if got.Schedule.Time != clock || (got.Schedule.Day == nil) != (day == nil) || day != nil && *got.Schedule.Day != *day || *got.Enabled != enabled {
			t.Errorf("%s: schedule = %+v, enabled = %v", what, got.Schedule, *got.Enabled)
		}
		if next == "" && got.NextRunAt != nil || next != "" && (got.NextRunAt == nil || got.NextRunAt.Format(time.RFC3339) != next) {
			t.Errorf("%s: next run = %v, want %q", what, got.NextRunAt, next)
		}
	}
	edit := func(change any) {
		t.Helper()
		var a planAnswer
		if status := i.api(t, "PUT", "/api/plans/1", change, nil); status != 204 {
			t.Fatalf("edit = %d %+v", status, a)
		}
	}
	want("new plan", nil, "02:00", true, "2030-01-03T02:00:00Z")
	p.Schedule = &schedule{new(6), "03:30"}
	edit(p)
	want("weekly", new(6), "03:30", true, "2030-01-05T03:30:00Z")
	p.Name, p.Schedule = "B", nil
	edit(p)
	want("another setting changed", new(6), "03:30", true, "2030-01-05T03:30:00Z")
	edit(map[string]bool{"enabled": false})
	want("disabled", new(6), "03:30", false, "")
	if got := i.plans(t)[0]; got.Name != "B" || len(got.Folders) != 1 {
		t.Errorf("plan = %+v, want the rest unchanged", got)
	}
	edit(map[string]any{"enabled": true, "schedule": schedule{nil, "03:05"}})
	want("enabled", nil, "03:05", true, "2030-01-02T03:05:00Z")
}

// installed is an install in dir that finished setup, with a plan for each letter. Each plan has the
// folder and the name of its letter.
func installed(t *testing.T, dir string, c *clock, before, letters string) (service.Options, local, *instance, *service.Service) {
	t.Helper()
	var paths []string
	for _, letter := range letters {
		paths = append(paths, string(letter)+"/file")
	}
	o := withSources(t, awsOptions(dir, startStandIn(t)), paths...)
	o.Now = c.Now
	o, l := withRepository(t, o, before)
	i, s := launch(t, o)
	i.claim(t)
	i.connect(t, "/api/connection", connection())
	_, res := i.download(t, "")
	i.confirmKit(t, res)
	for _, letter := range letters {
		i.createPlan(t, plan{Name: string(letter), Folders: []string{filepath.Join(o.SourceDir, string(letter))}, StorageClass: "GLACIER"})
	}
	return o, l, i, s
}

func (i *instance) queue(t *testing.T, plan int) {
	t.Helper()
	if status := i.api(t, "POST", fmt.Sprintf("/api/plans/%d/runs", plan), nil, nil); status != 202 {
		t.Fatalf("run plan %d while another runs = %d, want 202", plan, status)
	}
}

func TestTheQueueKeepsItsOrderAndSurvivesARestart(t *testing.T) {
	t.Parallel()
	o, l, i, s := installed(t, t.TempDir(), newClock(), wait, "ABC")
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.queue(t, 3)
	i.queue(t, 2)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	release()
	i = start(t, o)
	i.send(t, "POST", "/api/session", body{"password": password})
	waitFor(t, "the last run", func() bool { return i.api(t, "GET", "/api/runs/3", nil, nil) == 200 })
	for id, plan := range map[int64]int64{2: 3, 3: 2} {
		if r := i.finish(t, id); r.Plan != plan || r.Result != "succeeded" {
			t.Errorf("run %d = %+v, want plan %d", id, r, plan)
		}
	}
	if r := i.run(t, 1); r.Result != "interrupted" {
		t.Errorf("run that was cut off = %+v", r)
	}
}

func TestARunRecordsHowLongItsPlanWaited(t *testing.T) {
	t.Parallel()
	c := newClock()
	_, l, i, s := installed(t, t.TempDir(), c, wait, "ABC")
	defer s.Close()
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.edit(t, 1, map[string]string{"name": "Renamed"})
	i.queue(t, 2)
	i.queue(t, 3)
	i.advance(t, c, 14*time.Minute)
	release()
	waitFor(t, "the last run", func() bool { return i.api(t, "GET", "/api/runs/3", nil, nil) == 200 })
	i.finish(t, 3)
	for id, want := range map[int64]struct {
		waited int64
		behind string
	}{
		1: {0, ""},
		2: {14 * 60, "A"}, // as the backup ahead of it was called
		3: {14 * 60, ""},  // two backups were ahead of it, so one name would not be the whole truth
	} {
		if r := i.run(t, id); r.StartedAt-r.QueuedAt != want.waited || r.QueuedBehind != want.behind {
			t.Errorf("run %d waited %d s behind %q, want %+v", id, r.StartedAt-r.QueuedAt, r.QueuedBehind, want)
		}
	}
	if r := i.plans(t)[1].Runs[0]; r.StartedAt-r.QueuedAt != 14*60 || r.QueuedBehind != "A" {
		t.Errorf("run of the plan = %+v, want the same", r)
	}
	i.backUp(t, 1)
	if r := i.run(t, 4); r.StartedAt != r.QueuedAt || r.QueuedBehind != "" {
		t.Errorf("run that did not wait = %+v", r)
	}
}

func TestADisabledPlanLeavesTheQueueAndDoesNotRun(t *testing.T) {
	t.Parallel()
	_, l, i, s := installed(t, t.TempDir(), newClock(), wait, "AB")
	defer s.Close()
	release := l.hold(t)
	defer release()
	first := i.startRun(t, 1)
	i.queue(t, 2)
	for _, plan := range []string{"1", "2"} {
		if status := i.api(t, "PUT", "/api/plans/"+plan, map[string]bool{"enabled": false}, nil); status != 204 {
			t.Fatalf("disable = %d", status)
		}
	}
	for plan, want := range map[string]string{"1": "a backup of this plan is already running", "2": "the plan is disabled, so enable it first", "9": "there is no such plan"} {
		var a planAnswer
		if i.api(t, "POST", "/api/plans/"+plan+"/runs", nil, &a); a.Error != want {
			t.Errorf("run plan %s = %q, want %q", plan, a.Error, want)
		}
	}
	release()
	// Turning a plan off doesn't stop the backup that is running.
	if r := i.finish(t, first); r.Result != "succeeded" {
		t.Errorf("run = %+v", r)
	}
	var a planAnswer
	if status := i.api(t, "POST", "/api/plans/2/runs", nil, &a); status != 409 || !strings.Contains(a.Error, "disabled") {
		t.Errorf("run a disabled plan = %d %+v", status, a)
	}
	if status := i.api(t, "GET", "/api/runs/2", nil, nil); status != 404 {
		t.Errorf("the plan that was disabled while it waited ran: %d", status)
	}
}

// No page deletes plans yet, so this checks the rule where every way to delete one has to pass.
func TestAPlanCannotBeDeletedWhileItRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	_, l, i, s := installed(t, dir, newClock(), wait, "A")
	defer s.Close()
	release := l.hold(t)
	defer release()
	id := i.startRun(t, 1)
	db := openDB(t, filepath.Join(dir, "rusticle.db")+"?_busy_timeout=5000")
	defer db.Close()
	if _, err := db.Exec("DELETE FROM plans"); err == nil || !strings.Contains(err.Error(), "while it is running") {
		t.Errorf("delete a running plan = %v", err)
	}
	release()
	i.finish(t, id)
	if _, err := db.Exec("DELETE FROM plans"); err != nil {
		t.Errorf("delete after the run = %v", err)
	}
}

func (i *instance) edit(t *testing.T, plan int, change any) {
	t.Helper()
	if status := i.api(t, "PUT", fmt.Sprintf("/api/plans/%d", plan), change, nil); status != 204 {
		t.Fatalf("edit plan %d = %d", plan, status)
	}
}

// advance moves the clock and signs in again, because sessions end after 12 hours.
func (i *instance) advance(t *testing.T, c *clock, d time.Duration) {
	t.Helper()
	c.Advance(d)
	if a := i.send(t, "POST", "/api/session", body{"password": password}); a.status != 204 {
		t.Fatalf("sign in = %+v", a)
	}
}

// Each clock change is followed for a few days: the plan runs once for each time it names.
func TestSchedulesFollowTheContainersClock(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		zone, now string
		schedule  schedule
		want      []string
	}{
		"clocks go forward": {"America/New_York", "2030-03-08T12:00:00-05:00", schedule{nil, "03:00"},
			[]string{"2030-03-09T03:00:00-05:00", "2030-03-10T03:00:00-04:00", "2030-03-11T03:00:00-04:00"}},
		"clocks skip the time, west": {"America/New_York", "2030-03-08T12:00:00-05:00", schedule{nil, "02:30"},
			[]string{"2030-03-09T02:30:00-05:00", "2030-03-10T03:30:00-04:00", "2030-03-11T02:30:00-04:00"}},
		"clocks skip the time, east": {"Europe/Berlin", "2030-03-29T12:00:00+01:00", schedule{nil, "02:30"},
			[]string{"2030-03-30T02:30:00+01:00", "2030-03-31T03:30:00+02:00", "2030-04-01T02:30:00+02:00"}},
		"clocks skip midnight on the day": {"America/Santiago", "2030-09-01T12:00:00-04:00", schedule{new(0), "00:00"},
			[]string{"2030-09-08T01:00:00-03:00", "2030-09-15T00:00:00-03:00"}},
		"clocks skip the time into the next day": {"America/Nuuk", "2030-03-29T12:00:00-02:00", schedule{nil, "23:30"},
			[]string{"2030-03-29T23:30:00-02:00", "2030-03-31T00:30:00-01:00", "2030-03-31T23:30:00-01:00"}},
		"clocks skip the weekly time into the next day": {"America/Scoresbysund", "2030-03-29T12:00:00-02:00", schedule{new(6), "23:30"},
			[]string{"2030-03-31T00:30:00-01:00", "2030-04-06T23:30:00-01:00"}},
		"clocks go back": {"Europe/Berlin", "2030-10-25T12:00:00+02:00", schedule{nil, "04:00"},
			[]string{"2030-10-26T04:00:00+02:00", "2030-10-27T04:00:00+01:00", "2030-10-28T04:00:00+01:00"}},
		"the time comes twice, west": {"America/New_York", "2030-11-02T12:00:00-04:00", schedule{nil, "01:30"},
			[]string{"2030-11-03T01:30:00-04:00", "2030-11-04T01:30:00-05:00"}},
		"the time comes twice, east": {"Europe/Berlin", "2030-10-26T12:00:00+02:00", schedule{nil, "02:30"},
			[]string{"2030-10-27T02:30:00+01:00", "2030-10-28T02:30:00+01:00"}},
		"weekly across a clock change": {"Europe/Berlin", "2030-10-26T12:00:00+02:00", schedule{new(6), "03:00"},
			[]string{"2030-11-02T03:00:00+01:00", "2030-11-09T03:00:00+01:00"}},
		"a new year, without clock changes": {"Asia/Kolkata", "2030-12-30T12:00:00+05:30", schedule{nil, "00:15"},
			[]string{"2030-12-31T00:15:00+05:30", "2031-01-01T00:15:00+05:30"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			zone, err := time.LoadLocation(c.zone)
			if err != nil {
				t.Fatal(err)
			}
			now, err := time.Parse(time.RFC3339, c.now)
			if err != nil {
				t.Fatal(err)
			}
			clock := &clock{now: now.In(zone)}
			_, _, i, s := installed(t, t.TempDir(), clock, "", "A")
			defer s.Close()
			// Pages show schedules in this time zone, not in the browser's.
			if u, _ := i.follow(t)(); u.Time.Format(time.RFC3339) != c.now {
				t.Errorf("live update at %v, want %s", u.Time, c.now)
			}
			i.edit(t, 1, map[string]any{"schedule": c.schedule})
			for n, want := range c.want {
				next := i.plans(t)[0].NextRunAt
				if got := next.Format(time.RFC3339); got != want {
					t.Fatalf("time %d = %s, want %s", n+1, got, want)
				}
				// A minute early, nothing happens. This also passes every hour that repeats or is skipped.
				i.advance(t, clock, next.Add(-time.Minute).Sub(clock.Now()))
				time.Sleep(1500 * time.Millisecond)
				if runs := i.plans(t)[0].Runs; len(runs) != n {
					t.Fatalf("%d runs before %s, want %d", len(runs), want, n)
				}
				clock.Advance(time.Minute)
				waitFor(t, "the run", func() bool { runs := i.plans(t)[0].Runs; return len(runs) == n+1 && runs[0].Result != "running" })
			}
		})
	}
}

func TestDuePlansRunOneByOneAndAreNotQueuedTwice(t *testing.T) {
	t.Parallel()
	c := newClock() // 03:04
	_, l, i, s := installed(t, t.TempDir(), c, wait, "ABCD")
	defer s.Close()
	release := l.hold(t)
	defer release()
	for plan := range 3 {
		i.edit(t, plan+1, map[string]any{"schedule": schedule{nil, "04:00"}})
	}
	i.edit(t, 4, map[string]any{"schedule": schedule{nil, "04:00"}, "enabled": false})
	i.startRun(t, 2)
	i.queue(t, 3)
	i.advance(t, c, time.Hour)
	waitFor(t, "plan 1 to join the queue", func() bool { return i.plans(t)[0].QueuedAt != nil })
	i.advance(t, c, 24*time.Hour) // the first backup takes longer than a day
	time.Sleep(1500 * time.Millisecond)
	if u, _ := i.follow(t)(); len(u.Running) != 1 || !slices.Equal(u.Queued, []int64{3, 1}) {
		t.Errorf("live update = %+v, %v, want plan 2 with 3 and 1 waiting once each", u.Running, u.Queued)
	}
	release()
	waitFor(t, "all runs", func() bool { return i.api(t, "GET", "/api/runs/3", nil, nil) == 200 })
	i.finish(t, 3)
	time.Sleep(1500 * time.Millisecond)
	for n, want := range []int{1, 1, 1, 0} {
		if runs := i.plans(t)[n].Runs; len(runs) != want {
			t.Errorf("plan %d ran %d times, want %d", n+1, len(runs), want)
		}
	}
	// Enabling a plan doesn't make up for what it missed.
	i.edit(t, 4, map[string]bool{"enabled": true})
	i.advance(t, c, time.Minute)
	time.Sleep(1500 * time.Millisecond)
	if runs := i.plans(t)[3].Runs; len(runs) != 0 {
		t.Errorf("a plan ran as soon as it was enabled")
	}
	i.advance(t, c, 24*time.Hour)
	waitFor(t, "the enabled plan", func() bool { return len(i.plans(t)[3].Runs) == 1 })
}

func TestSchedulesSurviveAClockThatIsCorrected(t *testing.T) {
	t.Parallel()
	const night = 23 * time.Hour // from 03:04 to 02:04 the next day
	ran := func(t *testing.T, i *instance, want int) {
		t.Helper()
		time.Sleep(1500 * time.Millisecond)
		waitFor(t, "the runs", func() bool {
			runs := i.plans(t)[0].Runs
			return len(runs) >= want && (want == 0 || runs[0].Result != "running")
		})
		if n := len(i.plans(t)[0].Runs); n != want {
			t.Fatalf("%d runs, want %d", n, want)
		}
	}
	// Clocks are often a bit off. The same night must not count twice.
	t.Run("a little", func(t *testing.T) {
		t.Parallel()
		c := newClock()
		_, _, i, s := installed(t, t.TempDir(), c, "", "A")
		defer s.Close()
		i.advance(t, c, night-4*time.Minute)
		ran(t, i, 1)
		i.advance(t, c, -90*time.Second)
		ran(t, i, 1)
		i.advance(t, c, 90*time.Second)
		ran(t, i, 1)
		i.advance(t, c, 24*time.Hour)
		ran(t, i, 2)
	})
	t.Run("a little, right after the start", func(t *testing.T) {
		t.Parallel()
		c := &clock{now: time.Date(2030, 1, 2, 2, 0, 30, 0, time.UTC)}
		_, _, i, s := installed(t, t.TempDir(), c, "", "A")
		defer s.Close()
		i.advance(t, c, -90*time.Second)
		ran(t, i, 0)
		i.advance(t, c, 90*time.Second)
		ran(t, i, 1)
	})
	// A NAS without a battery for its clock may start far off, until it hears the time.
	for name, off := range map[string]time.Duration{"most of a day": 20 * time.Hour, "years": 5 * 365 * 24 * time.Hour} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			_, _, i, s := installed(t, t.TempDir(), c, "", "A")
			defer s.Close()
			i.advance(t, c, night+off-20*time.Hour)
			ran(t, i, 1)
			i.advance(t, c, -off)
			ran(t, i, 1)
			i.advance(t, c, 24*time.Hour)
			ran(t, i, 2)
		})
	}
}

// An edit that is on its way while another page disables the plan must not enable it again.
func TestAnEditKeepsWhatItLeavesOutAsItIsWhenItIsSaved(t *testing.T) {
	t.Parallel()
	_, _, i, s := installed(t, t.TempDir(), newClock(), "", "A")
	defer s.Close()
	body, send := io.Pipe()
	req, err := http.NewRequest("PUT", i.url+"/api/plans/1", body)
	if err != nil {
		t.Fatal(err)
	}
	saved := make(chan error)
	go func() {
		res, err := i.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode != 204 {
				err = fmt.Errorf("edit = %d", res.StatusCode)
			}
		}
		saved <- err
	}()
	fmt.Fprint(send, `{"name": "Slow`)
	time.Sleep(200 * time.Millisecond)
	i.edit(t, 1, map[string]bool{"enabled": false})
	fmt.Fprint(send, `"}`)
	send.Close()
	if err := <-saved; err != nil {
		t.Fatal(err)
	}
	if p := i.plans(t)[0]; p.Name != "Slow" || *p.Enabled {
		t.Errorf("plan = %s, enabled = %v, want the new name and still disabled", p.Name, *p.Enabled)
	}
	// The same with both at once, which has no fixed order.
	for n := range 200 {
		i.edit(t, 1, map[string]bool{"enabled": true})
		var wg sync.WaitGroup
		wg.Go(func() { i.edit(t, 1, map[string]bool{"enabled": false}) })
		wg.Go(func() { i.edit(t, 1, map[string]string{"name": fmt.Sprint("Name ", n)}) })
		wg.Wait()
		if p := i.plans(t)[0]; *p.Enabled || p.Name != fmt.Sprint("Name ", n) {
			t.Fatalf("round %d: plan = %s, enabled = %v", n, p.Name, *p.Enabled)
		}
	}
}

// Plan numbers are used again, so a new plan must not find a place in the queue.
func TestADeletedPlanLeavesTheQueue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	o, l, i, s := installed(t, dir, newClock(), wait, "AB")
	defer s.Close()
	release := l.hold(t)
	defer release()
	i.startRun(t, 1)
	i.queue(t, 2)
	db := openDB(t, filepath.Join(dir, "rusticle.db")+"?_busy_timeout=5000")
	defer db.Close()
	if _, err := db.Exec("DELETE FROM plans WHERE id = 2"); err != nil {
		t.Fatal(err)
	}
	if id := i.createPlan(t, plan{Name: "New", Folders: []string{filepath.Join(o.SourceDir, "B")}, StorageClass: "GLACIER"}); id != 2 {
		t.Fatalf("new plan = %d, and this test needs 2", id)
	}
	if p := i.plans(t)[1]; p.QueuedAt != nil {
		t.Error("the new plan waits in the place of the deleted one")
	}
}
