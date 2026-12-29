package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

type progress struct {
	Step             int
	Done, Uploaded   int64
	Total, Remaining *int64
	Lines            int
}

func (i *instance) progress(t *testing.T) progress {
	t.Helper()
	u, _ := i.follow(t)()
	if len(u.Running) != 1 {
		t.Fatalf("running = %+v", u.Running)
	}
	return u.Running[0].Progress
}

// fed makes rustic say what the test writes, and then make a real backup.
const fed = `if [ $backup ]; then cat "$(dirname "$0")/pipe"; fi`

// Steps and numbers are what rustic reports. Its estimate assumes that everything goes as fast as so far, which is
// wrong after it passed many files that didn't change, so it shows only once the speed has settled.
func TestLiveProgressShowsWhatRusticReports(t *testing.T) {
	t.Parallel()
	const gb = 1_000_000_000
	type said struct {
		elapsed, done, total, left int64
		step                       int
		reliable                   bool
	}
	for name, all := range map[string][]said{
		"a backup that begins with unchanged files": {
			{60, 1 * gb, 0, 0, 1, false}, // the total is not known yet
			{120, 500 * gb, 1000 * gb, 120, 2, false},
			{480, 502 * gb, 1000 * gb, 476, 2, false},
			{900, 505 * gb, 1000 * gb, 882, 2, false},
			{7200, 540 * gb, 1000 * gb, 6133, 2, false}, // hours later, the average is still far too high
			{7600, 542 * gb, 1000 * gb, 6422, 2, false},
		},
		"a first backup": {
			{0, 0, 1000 * gb, 0, 2, false},
			{300, 30 * gb, 1000 * gb, 9700, 2, false}, // too early to tell
			{599, 60 * gb, 1000 * gb, 9384, 2, false},
			{601, 61 * gb, 1000 * gb, 9251, 2, true},
			{5000, 500 * gb, 1000 * gb, 5000, 2, true},
			{5400, 501 * gb, 1000 * gb, 5378, 2, false}, // the connection got much slower
			{9999, 1000 * gb, 1000 * gb, 0, 3, false},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			i, l := alerting(t, startStandIn(t), newClock(), fed, "A")
			l.pipe(t)
			id := i.startRun(t, 1)
			pipe, err := os.OpenFile(filepath.Join(l.dir, "pipe"), os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer pipe.Close()
			if p := i.progress(t); p.Step != 0 || p.Total != nil || p.Remaining != nil || p.Done != 0 {
				t.Errorf("at first = %+v", p)
			}
			for n, c := range all {
				line := fmt.Sprintf(`{"message_type":"status","seconds_elapsed":%d,"bytes_done":%d,"error_count":0`, c.elapsed, c.done)
				if c.total > 0 {
					line += fmt.Sprintf(`,"percent_done":0.5,"total_bytes":%d`, c.total)
				}
				if c.left > 0 {
					line += fmt.Sprintf(`,"seconds_remaining":%d`, c.left)
				}
				fmt.Fprintln(pipe, line+"}")
				var p progress
				waitFor(t, "the next line", func() bool { p = i.progress(t); return p.Done == c.done && p.Step >= c.step })
				if p.Step != c.step || (p.Total != nil) != (c.total > 0) || c.total > 0 && *p.Total != c.total {
					t.Errorf("line %d: %+v, want step %d of %d bytes", n, p, c.step, c.total)
				}
				if (p.Remaining != nil) != c.reliable || c.reliable && *p.Remaining != c.left {
					t.Errorf("line %d: %+v, want an estimate: %v", n, p, c.reliable)
				}
			}
			pipe.Close()
			if r := i.finish(t, id); r.Result != "succeeded" || r.Files != 1 || r.Step != nil {
				t.Errorf("run = %+v", r)
			}
		})
	}
}

// The real rustic, so that an upgrade that changes its messages is noticed.
func TestRusticReportsItsProgress(t *testing.T) {
	t.Parallel()
	aws := startStandIn(t)
	o := withSources(t, awsOptions(t.TempDir(), aws), "a/file")
	i := start(t, o)
	i.setUp(t)
	i.createPlan(t, plan{Name: "A", Folders: []string{o.SourceDir + "/a"}, StorageClass: "GLACIER", Schedule: &schedule{new(2), "02:00"}})
	big := make([]byte, 5_000_000)
	for n := range big {
		big[n] = byte(n * n >> 7)
	}
	if err := os.WriteFile(filepath.Join(o.SourceDir, "a", "big"), big, 0o600); err != nil {
		t.Fatal(err)
	}
	aws.set(func() { aws.stored, aws.drops = map[string][]byte{}, true })
	id := i.startRun(t, 1)
	waitFor(t, "the total", func() bool { p := i.progress(t); return p.Total != nil && *p.Total > 5_000_000 && p.Step >= 2 })
	if status, refusal := i.cancel(t, id); status != 202 {
		t.Fatalf("cancel = %d %s", status, refusal)
	}
	if r := i.finish(t, id); r.Result != "cancelled" || r.Step == nil || *r.Step < 2 || r.Added != 0 {
		t.Errorf("run = %+v, want it to say how far it got", r)
	}
	aws.set(func() { aws.drops = false })
	i.api(t, "PUT", "/api/upload-limit", uploadLimit{new(1)}, nil) // rustic has to accept how it is written
	if r := i.finish(t, i.startRun(t, 1)); r.Result != "succeeded" || r.Files != 2 || r.Added == 0 {
		t.Errorf("run = %+v", r)
	}
}

func TestAFailedRunSaysHowFarItGot(t *testing.T) {
	t.Parallel()
	i, _ := alerting(t, startStandIn(t), newClock(), `if [ $backup ]; then echo '[INFO] starting to backup ["a"] ...' >&2; echo 'error: it broke' >&2; exit 1; fi`, "A")
	if r := i.backUp(t, 1); r.Result != "failed" || r.Step == nil || *r.Step != 1 {
		t.Errorf("run = %+v, want it to end while it scanned", r)
	}
}

// Live updates cost nothing while nobody looks. Not parallel, because it looks for streams in the whole process.
func TestLiveUpdatesStopWhenNoBrowserIsConnected(t *testing.T) {
	i := start(t, options(t.TempDir(), newClock())).claim(t)
	streams := func() int {
		stacks := make([]byte, 8<<20)
		return strings.Count(string(stacks[:runtime.Stack(stacks, true)]), "(*Service).events(")
	}
	res, err := i.Get(i.url + "/api/events")
	if err != nil {
		t.Fatal(err)
	}
	if n := streams(); n != 1 {
		t.Fatalf("%d streams with one page open, so this test counts wrongly", n)
	}
	res.Body.Close()
	began := time.Now()
	waitFor(t, "the service to stop", func() bool { return streams() == 0 })
	if took := time.Since(began); took > time.Second {
		t.Errorf("it went on for %v after the page was closed", took)
	}
}
