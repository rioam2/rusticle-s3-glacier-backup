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

// crash is an install whose Rusticle was killed while plan A had stopped "app", which shares the network of "db".
// B stops nothing.
type crash struct {
	*instance
	d    *standInDocker
	c    *clock
	o    service.Options
	l    local
	hook *receiver
	aws  *standIn
}

// crashed kills Rusticle when Docker is asked to do call, or during the backup without one: it puts the database back
// as it was then, and the containers too. The next start is up to the test.
func crashed(t *testing.T, call string) *crash {
	t.Helper()
	x := &crash{c: newClock(), d: startDocker(t, running("db"), sharing("app", "db")), hook: startReceiver(t), aws: startStandIn(t)}
	i, s, o, l := launchAlerting(t, x.aws, x.c, wait, "A", "B")
	x.instance, x.o, x.l = i, o, l
	i.setWebhook(t, x.hook.address)
	i.stops(t, x.d, 1, "db", "app")
	i.waitForCopy(t, "saved")
	path := filepath.Join(o.ConfigDir, "rusticle.db")
	kept := filepath.Join(t.TempDir(), "kept.db")
	var states []string
	keep := func() {
		db := openDB(t, path)
		defer db.Close()
		if _, err := db.Exec("VACUUM INTO ?", kept); err != nil {
			t.Error(err)
		}
		x.d.set(func() {
			for _, c := range x.d.containers {
				states = append(states, c.State)
			}
		})
	}
	release := l.hold(t)
	now := make(chan struct{})
	x.d.set(func() {
		x.d.before = func(did string) {
			if did == call {
				keep()
				close(now)
			}
		}
	})
	i.startRun(t, 1)
	if call == "" {
		waitFor(t, "rustic to start", func() bool { return x.backups() == 1 })
		keep()
	} else {
		<-now
		waitFor(t, "rustic to start", func() bool { return x.backups() == 1 })
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	release()
	if err := os.Rename(kept, path); err != nil {
		t.Fatal(err)
	}
	x.d.set(func() {
		x.d.before = nil
		for n, c := range x.d.containers {
			c.State = states[n]
		}
	})
	x.d.called()
	return x
}

func (x *crash) backups() int { return strings.Count(x.l.argumentsSoFar(), " backup ") }

func (x *crash) start(t *testing.T) { t.Helper(); x.instance = again(t, x.o) }

// settled waits until Rusticle knows what became of each container of run 1.
func (x *crash) settled(t *testing.T) (r run) {
	t.Helper()
	waitFor(t, "the containers to be dealt with", func() bool {
		r = x.run(t, 1)
		return !slices.ContainsFunc(r.Containers, stoppedContainer.down)
	})
	return r
}

// about returns the webhook's alerts about an event.
func (h *receiver) about(event string) (found []webhookAlert) {
	for _, a := range h.alerts() {
		if a.Event == event {
			found = append(found, a)
		}
	}
	return found
}

func TestAfterACrashContainersStartBeforeAnythingElse(t *testing.T) {
	t.Parallel()
	x := crashed(t, "")
	edit(t, x.o.ConfigDir+"/rusticle.db", "INSERT INTO queue (plan, queued_at) VALUES (2, 1); INSERT OR REPLACE INTO upload_limit VALUES (1, 7)")
	saves, seen := x.aws.saves(), make(chan string, 2)
	x.d.set(func() {
		x.d.before = func(call string) {
			time.Sleep(300 * time.Millisecond) // for what must not go first to show itself
			seen <- fmt.Sprintf("%s after %d backups and %d saves", call, x.backups()-1, x.aws.saves()-saves)
		}
	})
	x.start(t)
	for _, want := range []string{"start db after 0 backups and 0 saves", "start app after 0 backups and 0 saves"} {
		select {
		case got := <-seen:
			if got != want {
				t.Errorf("%s, want %s", got, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("nothing, want %s", want)
		}
	}
	r := x.settled(t)
	if r.Result != "interrupted" || len(r.Containers) != 2 || x.d.state("db") != "running" || x.d.state("app") != "running" {
		t.Errorf("run = %+v", r)
	}
	waitFor(t, "the other backup", func() bool { return len(x.runsOf(t, 2)) == 1 })
	if r := x.finish(t, 2); r.Result != "succeeded" || len(x.runsOf(t, 1)) != 1 {
		t.Errorf("run of B = %+v, and A has %d", r, len(x.runsOf(t, 1)))
	}
	waitFor(t, "the settings copy", func() bool { return x.aws.saves() > saves })
	if a := x.hook.about("containers"); len(a) != 0 {
		t.Errorf("alerts = %+v, want none about containers that run", a)
	}
	if got := x.d.called(); !slices.Equal(got, []string{"start db", "start app"}) {
		t.Errorf("calls = %q", got)
	}
}

func TestAfterACrashOnlyWhatRusticleStoppedStarts(t *testing.T) {
	t.Parallel()
	set := func(name, state string) func(t *testing.T, x *crash) {
		return func(t *testing.T, x *crash) {
			x.d.set(func() {
				for _, c := range x.d.containers {
					if c.Name == name {
						c.State = state
					}
				}
			})
		}
	}
	replace := func(name, state string) func(t *testing.T, x *crash) {
		return func(t *testing.T, x *crash) {
			x.d.set(func() {
				x.d.remove(name)
				x.d.containers = append(x.d.containers, &fakeContainer{Name: name, State: state, Network: "new"})
			})
		}
	}
	change := func(endpoint any) func(t *testing.T, x *crash) {
		return func(t *testing.T, x *crash) {
			edit(t, x.o.ConfigDir+"/rusticle.db", fmt.Sprintf("DELETE FROM docker WHERE %[1]v IS NULL; UPDATE docker SET endpoint = coalesce(%[1]v, endpoint)", endpoint))
		}
	}
	for name, c := range map[string]struct {
		killed  string // while Docker did this. Empty for during the backup
		then    func(t *testing.T, x *crash)
		app, db string // their states in the end
		alert   string // part of it, or empty for none
	}{
		"both down":                             {app: "running", db: "running"},
		"killed while the first stopped":        {killed: "stop app", app: "running", db: "running"},
		"killed between them":                   {killed: "stop db", app: "running", db: "running"},
		"started by hand":                       {then: func(t *testing.T, x *crash) { set("db", "running")(t, x); set("app", "running")(t, x) }, app: "running", db: "running"},
		"replaced by one that runs":             {then: replace("app", "running"), app: "running", db: "running"},
		"replaced by one that never ran":        {then: replace("app", "created"), app: "running", db: "running"},
		"replaced by one that somebody stopped": {then: replace("app", "exited"), app: "exited", db: "running", alert: "app: A new container took its place, and something else stopped that one."},
		"removed": {then: func(t *testing.T, x *crash) { x.d.set(func() { x.d.remove("db") }) }, app: "exited", db: "gone",
			alert: "app: It shares the network of db, which did not start. db: It no longer exists."},
		"Docker access taken away": {then: change("NULL"), app: "exited", db: "exited", alert: "app: Rusticle has no access to Docker anymore. db: Rusticle has no access"},
		// It was noted that this one had started, so somebody else stopped it since.
		"one had started again": {then: func(t *testing.T, x *crash) {
			edit(t, x.o.ConfigDir+"/rusticle.db", "UPDATE stopped_containers SET started_at = 5 WHERE name = 'app'")
		}, app: "exited", db: "running"},
		// Rusticle had found out that it didn't stop the first one in the list.
		"one was not stopped after all": {then: func(t *testing.T, x *crash) {
			edit(t, x.o.ConfigDir+"/rusticle.db", "DELETE FROM stopped_containers WHERE name = 'app'")
		}, app: "exited", db: "running"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := crashed(t, c.killed)
			if c.then != nil {
				c.then(t, x)
			}
			x.start(t)
			time.Sleep(1500 * time.Millisecond) // more than one try
			x.c.Advance(2 * time.Minute)        // now no stop from before can go on
			r := x.settled(t)
			if app, db := x.d.state("app"), x.d.state("db"); app != c.app || db != c.db {
				t.Errorf("app is %s and db is %s, want %s and %s", app, db, c.app, c.db)
			}
			for _, call := range x.d.called() {
				if strings.HasPrefix(call, "stop") {
					t.Errorf("calls have %s", call)
				}
			}
			if c.alert == "" {
				time.Sleep(200 * time.Millisecond)
				if a := x.hook.about("containers"); len(a) != 0 {
					t.Errorf("alerts = %+v, want none", a)
				}
				return
			}
			waitFor(t, "the alert", func() bool { return len(x.hook.about("containers")) == 1 })
			if a := x.hook.about("containers")[0]; a.Plan != "A" || a.Run != 1 || !strings.Contains(a.Text, c.alert) || !strings.Contains(a.Text, "stored backups are not affected") {
				t.Errorf("alert = %+v, want %q", a, c.alert)
			}
			if r.Result != "interrupted" || !strings.Contains(x.attention(t), "not start again") {
				t.Errorf("run = %+v, bell = %s", r, x.attention(t))
			}
		})
	}
}

// Docker goes on with a stop although Rusticle, which asked for it, was killed. The real one answers 304 to a start meanwhile.
func TestAStopThatEndsAfterTheCrashIsUndone(t *testing.T) {
	t.Parallel()
	x := crashed(t, "stop db") // app is down
	x.start(t)
	waitFor(t, "db to be tried twice", func() bool {
		x.d.mu.Lock()
		defer x.d.mu.Unlock()
		return len(x.d.calls) >= 2
	})
	if app := x.d.state("app"); app != "exited" {
		t.Errorf("app is %s, want it to wait until the network of db is there to stay", app)
	}
	x.d.set(func() { x.d.containers[0].State = "exited" })
	r := x.settled(t)
	if x.d.state("db") != "running" || x.d.state("app") != "running" {
		t.Errorf("db is %s and app is %s: %+v", x.d.state("db"), x.d.state("app"), r)
	}
}

// When a NAS boots, Rusticle may be up before Docker answers.
func TestContainersWaitForDockerAfterACrashWithoutHoldingUpTheService(t *testing.T) {
	t.Parallel()
	x := crashed(t, "")
	edit(t, x.o.ConfigDir+"/rusticle.db", "INSERT INTO queue (plan, queued_at) VALUES (2, 1)")
	x.d.set(func() { x.d.answers["list"] = 503 })
	x.start(t) // returns although Docker doesn't answer
	if status := x.health(t); status != 200 {
		t.Errorf("health = %d", status)
	}
	if r := x.run(t, 1); r.Result != "interrupted" {
		t.Errorf("run that was cut off = %+v", r)
	}
	var a answer
	if status := x.api(t, "POST", "/api/plans/2/runs", nil, &a); status != 503 || !strings.Contains(a.Error, "first starts the containers") {
		t.Errorf("run = %d %+v, want a refusal", status, a)
	}
	x.c.Advance(4*time.Minute + 50*time.Second)
	time.Sleep(1500 * time.Millisecond)
	if n := x.backups(); n != 1 || len(x.hook.about("containers")) != 0 {
		t.Errorf("%d more backups and the alerts %+v before the time is over", n-1, x.hook.about("containers"))
	}

	// That takes too long. Backups that stop nothing go on, and somebody has to look at it.
	x.c.Advance(10 * time.Second)
	waitFor(t, "the other backup", func() bool { return len(x.runsOf(t, 2)) == 1 })
	x.finish(t, 2)
	x.advance(t, x.c, time.Minute)
	waitFor(t, "the alert", func() bool { return len(x.hook.about("containers")) == 1 })
	if a := x.hook.about("containers")[0]; a.Plan != "A" || a.Run != 1 || !strings.Contains(a.Title, "containers are still stopped") || !strings.Contains(a.Text, "app, db") || !strings.Contains(a.Text, "the proxy answered 503") {
		t.Errorf("alert = %+v", a)
	}
	if got := x.attention(t); !strings.Contains(got, "A: containers are still stopped") {
		t.Errorf("bell = %s", got)
	}
	x.d.set(func() { clear(x.d.answers); x.d.answers["start db"] = 503 })
	if r := x.backUp(t, 1); r.Result != "failed" || !strings.Contains(r.Problem.Text, "still starting those that an earlier backup stopped: app, db") {
		t.Errorf("run that would stop containers = %+v %+v", r, r.Problem)
	}
	var calls []string
	waitFor(t, "a start that gets no answer", func() bool { calls = append(calls, x.d.called()...); return slices.Contains(calls, "start db") })
	for _, call := range calls {
		if strings.HasPrefix(call, "stop") {
			t.Errorf("calls have %s", call)
		}
	}

	// The user finds out that the proxy has moved.
	d := startDocker(t, x.d.containers...)
	if status := x.api(t, "PUT", "/api/docker", map[string]string{"endpoint": d.endpoint()}, nil); status != 204 {
		t.Fatalf("save the endpoint = %d", status)
	}
	if r := x.settled(t); d.state("db") != "running" || d.state("app") != "running" || r.Containers[0].Problem != "" {
		t.Errorf("run = %+v", r)
	}
	if r := x.backUp(t, 1); r.Result != "succeeded" || len(r.Containers) != 2 {
		t.Errorf("run afterwards = %+v %+v", r, r.Problem)
	}
	x.advance(t, x.c, time.Minute)
	waitFor(t, "a quiet bell", func() bool { return !strings.Contains(x.attention(t), "containers") })
	if a := x.hook.about("containers"); len(a) != 1 {
		t.Errorf("alerts = %+v, want no more", a)
	}
}

// startsFail is a backup of plan A that waits, with the containers vpn, torrent and db stopped. torrent has the network of vpn.
func startsFail(t *testing.T, script string) (x *crash, s *service.Service, release func()) {
	t.Helper()
	x = &crash{c: newClock(), d: startDocker(t, running("vpn"), sharing("torrent", "vpn"), running("db")), hook: startReceiver(t), aws: startStandIn(t)}
	x.instance, s, x.o, x.l = launchAlerting(t, x.aws, x.c, script, "A")
	x.setWebhook(t, x.hook.address)
	x.stops(t, x.d, 1, "vpn", "db")
	release = x.l.hold(t)
	t.Cleanup(release)
	x.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return x.backups() == 1 })
	return x, s, release
}

func TestAContainerThatDoesNotStartSendsAnAlertEachTimeAndKeepsTheResult(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ script, result string }{
		"succeeded": {wait, "succeeded"},
		"failed":    {wait + "\nif [ $backup ]; then echo 'error: PermissionDenied (persistent) at write, response: Parts { status: 403 }' >&2; exit 1; fi", "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x, s, release := startsFail(t, c.script)
			x.d.set(func() { x.d.answers["start vpn"] = 500 })
			release()
			r := x.finish(t, 1)
			if r.Result != c.result || r.Problem != nil && strings.Contains(r.Problem.Title, "ontainer") || x.d.state("db") != "running" {
				t.Errorf("run = %+v %+v, want its own result", r, r.Problem)
			}
			waitFor(t, "the alert", func() bool { return len(x.hook.about("containers")) == 1 })
			a := x.hook.about("containers")[0]
			if a.Plan != "A" || a.Run != 1 || a.Result != "" || a.Title != "A: 2 containers did not start again" ||
				!strings.Contains(a.Text, "vpn: Docker says: it broke.") || !strings.Contains(a.Text, "torrent: It shares the network of vpn, which did not start.") || strings.Contains(a.Text, "db") {
				t.Errorf("alert = %+v", a)
			}
			if c.result == "failed" {
				waitFor(t, "the alert about the backup", func() bool { return len(x.hook.about("run")) == 1 })
			}
			waitFor(t, "the emails", func() bool {
				return slices.ContainsFunc(x.aws.sent(), func(e email) bool {
					return e.subject == "Rusticle: containers are still stopped" && strings.Contains(e.text, "Run: 1")
				})
			})
			if got := x.attention(t); !strings.Contains(got, "A: 2 containers did not start again") {
				t.Errorf("bell = %s", got)
			}

			// Nobody is told twice, also not after a restart.
			x.advance(t, x.c, time.Minute)
			time.Sleep(1200 * time.Millisecond)
			x.instance, s = restart(t, s, x.o, x.c, time.Hour)
			x.advance(t, x.c, time.Minute)
			time.Sleep(1200 * time.Millisecond)
			if a := x.hook.about("containers"); len(a) != 1 {
				t.Errorf("alerts = %+v, want one", a)
			}
			if got := x.attention(t); !strings.Contains(got, "A: 2 containers did not start again") {
				t.Errorf("bell after a restart = %s", got)
			}

			// A backup that stops nothing changes nothing about that.
			x.d.set(func() { x.d.answers["list"] = 503 })
			if r := x.backUp(t, 1); r.Result != "failed" || len(r.Containers) != 0 {
				t.Errorf("run without Docker = %+v", r)
			}
			if got := x.attention(t); !strings.Contains(got, "A: 2 containers did not start again") {
				t.Errorf("bell after a backup that stopped nothing = %s", got)
			}

			// The user starts them, and the next backup does it again.
			x.d.set(func() {
				delete(x.d.answers, "list")
				for _, c := range x.d.containers {
					c.State = "running"
				}
			})
			x.backUp(t, 1)
			waitFor(t, "another alert", func() bool { return len(x.hook.about("containers")) == 2 })
			x.d.set(func() {
				clear(x.d.answers)
				for _, c := range x.d.containers {
					c.State = "running"
				}
			})
			x.backUp(t, 1)
			if got := x.attention(t); strings.Contains(got, "containers") {
				t.Errorf("bell after a backup that started all of them = %s", got)
			}
		})
	}
}

// A NAS that shuts down may stop Docker or the socket proxy before Rusticle.
func TestContainersThatCannotStartWhileRusticleStopsAreStartedByTheNextOne(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"no answer": 503, "refused": 500} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x, s, _ := startsFail(t, wait)
			x.d.set(func() { x.d.answers["start vpn"], x.d.answers["start db"] = status, status })
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			x.d.set(func() { clear(x.d.answers) })
			x.start(t)
			if r := x.settled(t); r.Result != "interrupted" || x.d.state("vpn") != "running" || x.d.state("torrent") != "running" || x.d.state("db") != "running" {
				t.Errorf("run = %+v", r)
			}
			if a := x.hook.about("containers"); len(a) != 0 {
				t.Errorf("alerts = %+v", a)
			}
		})
	}
}

func TestDockerThatIsGoneWhenTheBackupEndsIsWaitedFor(t *testing.T) {
	t.Parallel()
	x, _, release := startsFail(t, wait)
	x.d.set(func() { x.d.answers["list"], x.d.answers["start db"], x.d.answers["start vpn"] = 503, 503, 503 })
	release()
	waitFor(t, "a first try", func() bool { return strings.Contains(strings.Join(x.d.called(), ", "), "start ") })
	x.c.Advance(time.Minute + time.Second)
	if r := x.finish(t, 1); r.Result != "succeeded" {
		t.Errorf("run = %+v, want it to end without Docker", r)
	}
	x.advance(t, x.c, 5*time.Minute)
	x.advance(t, x.c, time.Minute)
	waitFor(t, "the alert", func() bool { return len(x.hook.about("containers")) == 1 })
	if a := x.hook.about("containers")[0]; !strings.Contains(a.Text, "torrent, vpn, db") && !strings.Contains(a.Text, "db, torrent, vpn") {
		t.Errorf("alert = %+v, want all names", a)
	}
	x.d.set(func() { clear(x.d.answers) })
	x.settled(t)
	if x.d.state("vpn") != "running" || x.d.state("torrent") != "running" || x.d.state("db") != "running" {
		t.Error("containers are down although Docker is back")
	}
}

// limited is a backup of plan A that waits, with the container db stopped for at most the plan's hours.
func limited(t *testing.T, script string, hours any) (x *crash, release func()) {
	t.Helper()
	x = &crash{c: newClock(), d: startDocker(t, running("db")), hook: startReceiver(t), aws: startStandIn(t)}
	x.instance, _, x.o, x.l = launchAlerting(t, x.aws, x.c, script, "A")
	x.setWebhook(t, x.hook.address)
	x.stops(t, x.d, 1, "db")
	if hours != nil {
		x.edit(t, 1, map[string]any{"stopHours": hours})
	}
	release = x.l.hold(t)
	t.Cleanup(release)
	x.startRun(t, 1)
	waitFor(t, "rustic to start", func() bool { return x.backups() == 1 })
	return x, release
}

const early = "Containers had to start again before the backup had finished"

func TestContainersStartWhenTheirTimeIsOverAndTheBackupGoesOn(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		hours  any // nil for the default
		lasts  time.Duration
		script string // what rustic does at the end
		then   func(t *testing.T, x *crash)
		result string
		text   string // of the problem
	}{
		"the default": {lasts: 2 * time.Hour, script: wait, result: "succeededWithWarnings", text: "stopped for 2 hours"},
		"its own":     {hours: 1, lasts: time.Hour, script: wait, result: "succeededWithWarnings", text: "stopped for 1 hour,"},
		"with warnings": {lasts: 2 * time.Hour, script: wait + "\n" + `if [ $backup ]; then real "$@"; echo '{"message_type":"error","error":{"message":"Error: x"},"during":"archival","item":"/source/a"}' >&2; exit 3; fi`,
			result: "succeededWithWarnings", text: "Also: 1 file or folder could not be read"},
		"failed":    {lasts: 2 * time.Hour, script: wait + "\nif [ $backup ]; then exit 1; fi", result: "failed", text: "ended with an error"},
		"cancelled": {lasts: 2 * time.Hour, script: wait, then: func(t *testing.T, x *crash) { x.cancel(t, 1) }, result: "cancelled", text: "No new snapshot was confirmed"},
		// A run uses the settings that it started with.
		"raised meanwhile": {hours: 1, lasts: time.Hour, script: wait, result: "succeededWithWarnings", text: "stopped for 1 hour,"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x, release := limited(t, c.script, c.hours)
			if name == "raised meanwhile" {
				x.edit(t, 1, map[string]any{"stopHours": 5})
			}
			x.c.Advance(c.lasts - time.Second)
			time.Sleep(1200 * time.Millisecond)
			if db := x.d.state("db"); db != "exited" {
				t.Fatalf("db is %s before its time is over", db)
			}
			x.c.Advance(time.Second)
			waitFor(t, "db to start", func() bool { return x.d.state("db") == "running" })
			waitFor(t, "the run to know", func() bool { r := x.run(t, 1); return len(r.Containers) == 1 && r.Containers[0].StartedAt != nil })
			if r := x.run(t, 1); r.Result != "running" {
				t.Errorf("run = %+v, want it to go on", r)
			}
			if c.then != nil {
				c.then(t, x)
			} else {
				release()
			}
			r := x.finish(t, 1)
			if r.Result != c.result || r.Problem == nil || !strings.Contains(r.Problem.Title+r.Problem.Text, c.text) || (r.Problem.Title == early) != (c.result == "succeededWithWarnings") {
				t.Errorf("run = %+v %+v, want it %s with %q", r, r.Problem, c.result, c.text)
			}
			if got := x.d.called(); !slices.Equal(got, []string{"stop db", "start db"}) {
				t.Errorf("calls = %q", got)
			}
			if c.result == "succeededWithWarnings" {
				waitFor(t, "the alert", func() bool { return len(x.hook.about("run")) == 1 })
				if a := x.hook.alerts(); len(a) != 1 || a[0].Result != c.result || a[0].Title != early {
					t.Errorf("alerts = %+v", a)
				}
			}
			if _, text := x.fullLog(t, 1); !strings.Contains(text, "WARN The containers start again while the backup goes on. They had been stopped for") || !strings.Contains(text, "db started again") {
				t.Errorf("log = %s", text)
			}
		})
	}
}

// What is already known about unread files must not hide that containers ran.
func TestAnEarlyStartIsANewProblem(t *testing.T) {
	t.Parallel()
	c, hook, aws := newClock(), startReceiver(t), startStandIn(t)
	i, l := alerting(t, aws, c, script, "A")
	i.setWebhook(t, hook.address)
	i.stops(t, startDocker(t, running("db")), 1, "db")
	long := func(do string) {
		t.Helper()
		release := l.hold(t)
		defer release()
		l.next(t, "hold "+do)
		id := i.startRun(t, 1)
		waitFor(t, "rustic to start", func() bool { return strings.Count(l.argumentsSoFar(), " backup ") == int(id) })
		c.Advance(2 * time.Hour)
		waitFor(t, "db to start", func() bool { return i.run(t, id).Containers[0].StartedAt != nil })
		release()
		i.finish(t, id)
	}
	wantAlerts := func(n int, last string) {
		t.Helper()
		waitFor(t, "the alert", func() bool { return len(hook.alerts()) >= n })
		i.advance(t, c, time.Minute)
		time.Sleep(1200 * time.Millisecond)
		if a := hook.alerts(); len(a) != n || !strings.Contains(a[n-1].Title, last) {
			t.Fatalf("alerts = %+v, want %d and the last about %q", a, n, last)
		}
	}
	l.next(t, "skip a")
	i.backUp(t, 1)
	wantAlerts(1, "could not be read")
	long("skip a")
	wantAlerts(2, early)
	long("skip a")
	wantAlerts(2, early)
}

func TestContainersStartAndAnAlertIsSentIfTheDatabaseCannotBeWrittenMeanwhile(t *testing.T) {
	t.Parallel()
	for name, broken := range map[string]bool{"they start": false, "one doesn't": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x, release := limited(t, wait, nil)
			if broken {
				x.d.set(func() { x.d.answers["start db"] = 500 })
			}
			unlock := lock(t, x.o)
			x.advance(t, x.c, time.Minute)
			waitFor(t, "the alert", func() bool { return len(x.hook.about("database")) == 1 })
			waitFor(t, "db to be started", func() bool { return slices.Contains(x.d.called(), "start db") })
			if status := x.health(t); status != 503 {
				t.Errorf("health = %d", status)
			}
			if broken {
				waitFor(t, "the alert about db", func() bool { return len(x.hook.about("containers")) == 1 })
			} else if db := x.d.state("db"); db != "running" {
				t.Errorf("db is %s", db)
			}
			if r := x.run(t, 1); r.Result != "running" {
				t.Errorf("run = %+v, want it to go on", r)
			}
			unlock()
			r := x.settled(t)
			if (r.Containers[0].StartedAt == nil) != broken {
				t.Errorf("run once it can be saved = %+v", r)
			}
			release()
			if r = x.finish(t, 1); r.Result != "succeededWithWarnings" || r.Problem.Title != early || !strings.Contains(r.Problem.Text, "could not write to its database") {
				t.Errorf("run = %+v %+v", r, r.Problem)
			}
			x.advance(t, x.c, time.Minute)
			time.Sleep(1200 * time.Millisecond)
			if d, c := len(x.hook.about("database")), len(x.hook.about("containers")); d != 1 || c == 1 != broken || c > 1 {
				t.Errorf("%d alerts about the database and %d about containers", d, c)
			}
		})
	}
}

func TestTheTimeLimitIsASettingOfThePlan(t *testing.T) {
	t.Parallel()
	i, _, _, _ := planned(t, "")
	if h := i.plans(t)[0].StopHours; h != 2 {
		t.Errorf("limit of a new plan = %d hours, want 2", h)
	}
	i.edit(t, 1, map[string]any{"stopHours": 168})
	i.edit(t, 1, map[string]any{"name": "Renamed"})
	if h := i.plans(t)[0].StopHours; h != 168 {
		t.Errorf("limit = %d hours, want 168", h)
	}
	for _, hours := range []any{0, -1, 169} {
		var a planAnswer
		if status := i.api(t, "PUT", "/api/plans/1", map[string]any{"stopHours": hours}, &a); status != 400 || !strings.Contains(a.Errors["stopHours"], "1 to 168") {
			t.Errorf("limit of %v hours = %d %+v", hours, status, a)
		}
	}
}

func TestAContainerWhoseStartGetsNoAnswerDoesNotHoldUpTheOthers(t *testing.T) {
	t.Parallel()
	for silent, other := range map[string]string{"vpn": "db", "db": "vpn"} { // whichever goes first
		t.Run(silent, func(t *testing.T) {
			t.Parallel()
			x, s, release := startsFail(t, wait)
			x.d.set(func() { x.d.answers["start "+silent] = 503 })
			if err := s.Close(); err != nil { // the next start has to start all of them
				t.Fatal(err)
			}
			release()
			x.d.set(func() {
				for _, c := range x.d.containers {
					c.State = "exited"
				}
			})
			edit(t, x.o.ConfigDir+"/rusticle.db", "UPDATE stopped_containers SET started_at = NULL")
			x.start(t)
			waitFor(t, other+" to start", func() bool { return x.d.state(other) == "running" })
			x.c.Advance(2 * time.Minute) // now no stop from before can go on
			waitFor(t, "the run to know", func() bool {
				return slices.ContainsFunc(x.run(t, 1).Containers, func(c stoppedContainer) bool { return c.Name == other && c.StartedAt != nil })
			})
			if got := x.d.state(silent); got != "exited" {
				t.Errorf("%s is %s", silent, got)
			}
		})
	}
}

// An alert about one that was refused doesn't tell anyone about those that wait for Docker.
func TestWaitingForDockerSendsAnAlertAlthoughAnotherContainerWasRefused(t *testing.T) {
	t.Parallel()
	x, _, release := startsFail(t, wait)
	x.d.set(func() { x.d.answers["start db"], x.d.answers["start vpn"] = 500, 503 })
	release()
	waitFor(t, "a first try", func() bool { return strings.Contains(strings.Join(x.d.called(), ", "), "start ") })
	x.c.Advance(time.Minute + time.Second)
	x.finish(t, 1)
	x.advance(t, x.c, time.Minute)
	waitFor(t, "the alert about db", func() bool { return len(x.hook.about("containers")) == 1 })
	time.Sleep(200 * time.Millisecond) // until it is saved who was told
	x.advance(t, x.c, 5*time.Minute)
	waitFor(t, "the alert about the others", func() bool { return len(x.hook.about("containers")) == 2 })
	if a := x.hook.about("containers")[1]; !strings.Contains(a.Title, "containers are still stopped") || !strings.Contains(a.Text, "torrent, vpn") {
		t.Errorf("alert = %+v", a)
	}
	x.advance(t, x.c, time.Minute)
	time.Sleep(1200 * time.Millisecond)
	if a := x.hook.about("containers"); len(a) != 2 {
		t.Errorf("alerts = %+v, want no more", a)
	}
}

func TestTheTimeLimitIsOnlyForContainersThatWereStopped(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(d *standInDocker){
		"stopped before": func(d *standInDocker) { d.containers[0].State = "exited" },
		"stopped by something else just now": func(d *standInDocker) {
			d.before = func(string) { d.set(func() { d.containers[0].State = "exited" }) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, d, hook := newClock(), startDocker(t, running("db")), startReceiver(t)
			i, l := alerting(t, startStandIn(t), c, wait, "A")
			i.setWebhook(t, hook.address)
			i.stops(t, d, 1, "db")
			d.set(func() { prepare(d) })
			release := l.hold(t)
			defer release()
			i.startRun(t, 1)
			waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
			c.Advance(3 * time.Hour)
			time.Sleep(1500 * time.Millisecond) // more than one look
			release()
			if r := i.finish(t, 1); r.Result != "succeeded" {
				t.Errorf("run = %+v %+v", r, r.Problem)
			}
			if a := hook.alerts(); len(a) != 0 {
				t.Errorf("alerts = %+v", a)
			}
		})
	}
}

// rustic can hang in a read that nothing ends, so a cancelled backup may still go on for long.
func TestTheTimeLimitHoldsWhileACancelledBackupEnds(t *testing.T) {
	t.Parallel()
	x, _ := limited(t, "trap '' TERM\n"+wait, nil) // it is killed after 3 seconds
	x.cancel(t, 1)
	x.c.Advance(2 * time.Hour)
	if r := x.finish(t, 1); r.Result != "cancelled" || x.d.state("db") != "running" {
		t.Errorf("run = %+v, db is %s", r, x.d.state("db"))
	}
	if _, text := x.fullLog(t, 1); !strings.Contains(text, "WARN The containers start again while the backup goes on") {
		t.Errorf("log = %s", text)
	}
}

func TestAnOldProblemWithTheDatabaseDoesNotStartContainersEarly(t *testing.T) {
	t.Parallel()
	c, d := newClock(), startDocker(t, running("db"))
	i, _, o, l := launchAlerting(t, startStandIn(t), c, wait, "A")
	i.stops(t, d, 1, "db")
	release := l.hold(t)
	defer release()
	unlock := lock(t, o)
	if status := i.api(t, "POST", "/api/plans/1/runs", nil, nil); status < 500 {
		t.Errorf("run = %d without a database", status)
	}
	unlock()
	waitFor(t, "a run", func() bool { return i.api(t, "POST", "/api/plans/1/runs", nil, nil) < 300 }) // the first may still fail
	waitFor(t, "rustic to start", func() bool { return strings.Contains(l.argumentsSoFar(), " backup ") })
	time.Sleep(1500 * time.Millisecond) // more than one look
	if db := d.state("db"); db != "exited" {
		t.Errorf("db is %s during the backup", db)
	}
	release()
	if r := i.finish(t, 1); r.Result != "succeeded" {
		t.Errorf("run = %+v %+v", r, r.Problem)
	}
}

// The version before this one left containers to the user after a crash.
func TestAfterAnUpgradeOldCrashesStartNothing(t *testing.T) {
	t.Parallel()
	for result, state := range map[string]string{"interrupted": "exited", "running": "running"} { // killed long ago, or just before the upgrade
		t.Run(result, func(t *testing.T) {
			t.Parallel()
			x := crashed(t, "")
			edit(t, x.o.ConfigDir+"/rusticle.db", undoLimit+"PRAGMA user_version = 14; UPDATE runs SET result = '"+result+"'")
			x.start(t)
			x.c.Advance(2 * time.Minute)
			r := x.settled(t)
			if db, app := x.d.state("db"), x.d.state("app"); db != state || app != state {
				t.Errorf("db is %s and app is %s, want %s", db, app, state)
			}
			if old := result == "interrupted"; (r.Containers[0].Problem != "") != old || strings.Contains(x.attention(t), "did not start again") != old {
				t.Errorf("run = %+v, bell = %s", r, x.attention(t))
			}
		})
	}
}
