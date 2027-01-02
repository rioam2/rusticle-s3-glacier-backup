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

const (
	day    = 24 * time.Hour
	toLate = 36 * time.Hour // a nightly plan's interval and the grace period, from when its last good backup ended
)

// events returns what the webhook was told, such as "late A".
func (h *receiver) events(event string) (plans []string) {
	for _, a := range h.alerts() {
		if a.Event == event {
			plans = append(plans, a.Plan)
		}
	}
	return plans
}

// wantHealth waits until the schedule has looked at the clock, then compares every plan.
func (i *instance) wantHealth(t *testing.T, what string, want ...string) {
	t.Helper()
	time.Sleep(1500 * time.Millisecond)
	var got []string
	for _, p := range i.plans(t) {
		got = append(got, p.Health)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("%s: plans are %v, want %v", what, got, want)
	}
}

// wantLate waits for the late alerts, first to last, and makes sure that there are no others.
func (h *receiver) wantLate(t *testing.T, what string, plans ...string) {
	t.Helper()
	waitFor(t, "the alerts: "+what, func() bool { return len(h.events("late")) >= len(plans) })
	time.Sleep(500 * time.Millisecond)
	got := h.events("late")
	slices.Sort(got)
	if !slices.Equal(got, plans) {
		t.Fatalf("%s: late alerts about %v, want %v", what, got, plans)
	}
}

// nightlies is an install with a webhook and a nightly plan for each letter. It is Wednesday, 03:04.
func nightlies(t *testing.T, c *clock, script, letters string) (*nightlyInstall, *instance) {
	t.Helper()
	aws, hook := startStandIn(t), startReceiver(t)
	i, s, o, l := launchAlerting(t, aws, c, script, strings.Split(letters, "")...)
	i.setWebhook(t, hook.address)
	for n := range letters {
		i.edit(t, n+1, map[string]any{"schedule": schedule{nil, "02:00"}})
	}
	i.waitForCopy(t, "saved") // as in launchAlerting
	n := &nightlyInstall{aws: aws, hook: hook, local: l, options: o, keyFile: filepath.Join(o.ConfigDir, "encryption.key")}
	n.restart = func(after time.Duration) *instance {
		i, s = restart(t, s, o, c, after)
		return i
	}
	n.unmount = func(letter string) {
		if err := os.Rename(filepath.Join(o.SourceDir, letter), filepath.Join(o.ConfigDir, letter)); err != nil {
			t.Fatal(err)
		}
	}
	n.mount = func(letter string) {
		if err := os.Rename(filepath.Join(o.ConfigDir, letter), filepath.Join(o.SourceDir, letter)); err != nil {
			t.Fatal(err)
		}
	}
	return n, i
}

type nightlyInstall struct {
	local
	aws            *standIn
	options        service.Options
	keyFile        string
	hook           *receiver
	restart        func(after time.Duration) *instance
	unmount, mount func(letter string)
}

// jump moves the clock, waits for the backups that it missed on the way, and lets the schedule look again.
func (i *instance) jump(t *testing.T, c *clock, d time.Duration, plans int) {
	t.Helper()
	i.advance(t, c, d-time.Minute)
	i.settle(t, plans)
	i.advance(t, c, time.Minute)
}

func TestALatePlanSendsItsOwnAlertOnceAndAHealthyOneHidesNothing(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, "", "ABC")
	for plan := range 3 {
		i.backUp(t, int64(plan+1))
	}
	i.wantHealth(t, "at first", "healthy", "healthy", "healthy")
	n.unmount("A")
	n.unmount("C")
	i.advance(t, c, 23*time.Hour) // Thursday 02:04
	i.settle(t, 3)
	i.wantHealth(t, "after a night", "failed", "healthy", "failed")
	i.advance(t, c, toLate-23*time.Hour-time.Minute)
	i.wantHealth(t, "a minute early", "failed", "healthy", "failed")
	n.hook.wantLate(t, "a minute early")
	i.advance(t, c, 2*time.Minute)
	i.wantHealth(t, "in time", "late", "healthy", "late")
	n.hook.wantLate(t, "in time", "A", "C")
	a := n.hook.alerts()[slices.IndexFunc(n.hook.alerts(), func(a webhookAlert) bool { return a.Event == "late" })]
	if a.Run != 0 || a.Result != "" || !strings.Contains(a.Text, "No backup of this plan has succeeded since 2030-01-02 03:04 UTC. Your stored backups are not affected.") || !strings.Contains(a.Text, "a folder is missing") {
		t.Errorf("alert = %+v", a)
	}
	if e := n.aws.sent()[slices.IndexFunc(n.aws.sent(), func(e email) bool { return strings.Contains(e.subject, "late") })]; e.subject != "Rusticle: a backup is late" || !strings.Contains(e.text, "Plan: ") {
		t.Errorf("email = %+v", e)
	}
	if got := i.attention(t); !strings.Contains(got, "A is late") || !strings.Contains(got, "C is late") || strings.Contains(got, "B is late") {
		t.Errorf("under the bell = %s", got)
	}

	// The problem goes on for a week, also through a restart and an edit that has nothing to do with it.
	for range 7 {
		i.advance(t, c, day)
		i.settle(t, 3)
	}
	i = n.restart(time.Minute)
	i.edit(t, 1, map[string]string{"name": "A2"})
	i.edit(t, 1, map[string]any{"schedule": schedule{nil, "02:30"}})
	i.wantHealth(t, "a week later", "late", "healthy", "late")
	n.hook.wantLate(t, "a week later", "A", "C")

	n.mount("A")
	i.backUp(t, 1)
	i.wantHealth(t, "after a good backup", "healthy", "healthy", "late")
	n.unmount("A")
	i.advance(t, c, day)
	i.settle(t, 3)
	i.jump(t, c, 13*time.Hour, 3)
	i.wantHealth(t, "late again", "late", "healthy", "late")
	n.hook.wantLate(t, "late again", "A", "A2", "C")
}

func TestWhatCountsAsLate(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]func(t *testing.T, c *clock, n *nightlyInstall, i *instance){
		"a plan that never succeeded is late after the same time": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.wantHealth(t, "new", "noBackupYet")
			n.unmount("A")
			i.advance(t, c, toLate-time.Minute)
			i.settle(t, 1)
			i.wantHealth(t, "a minute early", "failed")
			i.advance(t, c, 2*time.Minute)
			i.wantHealth(t, "in time", "late")
			n.hook.wantLate(t, "in time", "A")
			if got := i.attention(t); !strings.Contains(got, "No backup of this plan has succeeded yet. Nothing is stored for it.") {
				t.Errorf("under the bell = %s", got)
			}
		},
		"a schedule that names more backups starts counting when it is saved": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.edit(t, 1, map[string]any{"schedule": schedule{new(3), "02:00"}}) // Wednesdays
			i.backUp(t, 1)
			n.unmount("A")
			i.advance(t, c, 5*day)
			i.wantHealth(t, "weekly", "healthy")
			i.edit(t, 1, map[string]any{"schedule": schedule{nil, "02:00"}})
			i.wantHealth(t, "nightly, and the last backup is older than that", "waiting")
			i.advance(t, c, toLate-time.Minute)
			i.settle(t, 1)
			i.wantHealth(t, "a minute early", "failed")
			i.advance(t, c, 2*time.Minute)
			i.wantHealth(t, "in time", "late")
			// A weekly schedule allows this again.
			i.edit(t, 1, map[string]any{"schedule": schedule{new(3), "02:00"}})
			i.wantHealth(t, "weekly again", "failed")
			n.hook.wantLate(t, "in time", "A")
		},
		"a backup with a large drop in files is on time, also while nobody confirms it": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			folder := filepath.Join(n.options.SourceDir, "A")
			numbered(t, folder, 1, 20)
			n.next(t, "work")
			i.backUp(t, 1)
			clearFolder(t, folder)
			numbered(t, folder, 1, 2)
			for range 3 {
				i.advance(t, c, day)
				i.settle(t, 1)
			}
			i.wantHealth(t, "three nights later", "onTimeWithWarnings")
			if i.drop(t, 1) == 0 {
				t.Error("the drop was settled by itself")
			}
			n.hook.wantLate(t, "three nights later")
			n.unmount("A")
			i.jump(t, c, toLate+time.Minute, 1)
			i.wantHealth(t, "without more backups", "late")
			n.hook.wantLate(t, "without more backups", "A")
			if got := i.attention(t); !strings.Contains(got, "has succeeded since 2030-01-05") || !strings.Contains(got, "A: a large drop in files") {
				t.Errorf("under the bell = %s", got)
			}
		},
		"a weekly plan has a week": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.edit(t, 1, map[string]any{"schedule": schedule{new(3), "03:00"}})
			i.backUp(t, 1)
			n.unmount("A")
			i.advance(t, c, 7*day+12*time.Hour-time.Minute)
			i.settle(t, 1)
			i.wantHealth(t, "a minute early", "failed")
			i.advance(t, c, 2*time.Minute)
			i.wantHealth(t, "in time", "late")
			n.hook.wantLate(t, "in time", "A")
		},
		"a disabled plan is never late, and counts from when it is enabled": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.backUp(t, 1)
			i.edit(t, 1, map[string]bool{"enabled": false})
			n.unmount("A")
			i.advance(t, c, 10*day)
			i.wantHealth(t, "disabled", "disabled")
			i.edit(t, 1, map[string]bool{"enabled": true})
			i.wantHealth(t, "enabled, with an old backup", "waiting")
			i.advance(t, c, toLate-time.Minute)
			i.settle(t, 1)
			n.hook.wantLate(t, "a minute early")
			i.advance(t, c, 2*time.Minute)
			i.wantHealth(t, "in time", "late")
			n.hook.wantLate(t, "in time", "A")
			i.edit(t, 1, map[string]bool{"enabled": false})
			i.wantHealth(t, "disabled again", "disabled")
			if got := i.attention(t); strings.Contains(got, "late") {
				t.Errorf("under the bell = %s", got)
			}
		},
		"a backup with warnings counts as a success": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			n.next(t, "skip a")
			i.backUp(t, 1)
			i.wantHealth(t, "with warnings", "onTimeWithWarnings")
			for range 3 {
				i.advance(t, c, day)
				i.settle(t, 1)
			}
			i.wantHealth(t, "each night", "onTimeWithWarnings")
			n.hook.wantLate(t, "each night")
		},
		"a cancelled backup is no success and no problem": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.backUp(t, 1)
			defer n.hold(t)()
			n.next(t, "hold work")
			i.advance(t, c, day)
			waitFor(t, "the run", func() bool { return i.api(t, "GET", "/api/runs/2", nil, nil) == 200 })
			i.api(t, "POST", "/api/runs/2/cancel", nil, nil)
			i.finish(t, 2)
			i.wantHealth(t, "cancelled", "healthy")
			i.advance(t, c, 13*time.Hour)
			i.wantHealth(t, "later", "late")
			n.hook.wantLate(t, "later", "A")
		},
		"a success from a clock that was wrong doesn't count": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.advance(t, c, 5*365*day)
			i.settle(t, 1)
			i.wantHealth(t, "years ahead", "healthy")
			n.unmount("A")
			i.advance(t, c, -5*365*day+toLate+time.Minute)
			i.settle(t, 1)
			i.wantHealth(t, "corrected", "late")
		},
		"a schedule from a clock that was wrong counts from when that is corrected": func(t *testing.T, c *clock, n *nightlyInstall, i *instance) {
			i.advance(t, c, 5*365*day)
			i.settle(t, 1)
			i.edit(t, 1, map[string]any{"schedule": schedule{nil, "02:30"}})
			n.unmount("A")
			i.advance(t, c, -5*365*day)
			i.settle(t, 1)
			time.Sleep(1500 * time.Millisecond)
			n.hook.wantLate(t, "corrected")
			i.advance(t, c, toLate-time.Minute)
			i.settle(t, 1)
			time.Sleep(1500 * time.Millisecond)
			n.hook.wantLate(t, "a minute early")
			i.advance(t, c, 2*time.Minute)
			i.wantHealth(t, "in time", "late")
			n.hook.wantLate(t, "in time", "A")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			n, i := nightlies(t, c, script, "A")
			n.next(t, "work")
			test(t, c, n, i)
		})
	}
}

// The plan that uploads isn't late, but those behind it are, and say why.
func TestALongFirstBackupMakesOnlyTheOthersLate(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, script, "ABC")
	n.next(t, "work")
	i.backUp(t, 2)
	release := n.hold(t)
	defer release()
	n.next(t, "hold work")
	i.startRun(t, 1)
	for range 3 {
		i.advance(t, c, day)
		time.Sleep(1500 * time.Millisecond)
	}
	i.wantHealth(t, "after three days", "noBackupYet", "late", "late")
	n.hook.wantLate(t, "after three days", "B", "C")
	for _, a := range n.hook.alerts() {
		if a.Event == "late" && !strings.Contains(a.Text, "It waits for the backup of A to finish") {
			t.Errorf("alert = %+v, want it to name the backup in the way", a)
		}
	}
	release()
	i.settle(t, 3)
	i.wantHealth(t, "afterwards", "healthy", "healthy", "healthy")
	n.hook.wantLate(t, "afterwards", "B", "C")

	// A later one that takes this long is late too, because there is an older backup that gets out of date.
	release = n.hold(t)
	defer release()
	i.startRun(t, 1)
	for _, d := range []time.Duration{23 * time.Hour, 13*time.Hour + time.Minute} { // B and C join the queue in the first night
		i.advance(t, c, d)
		time.Sleep(1500 * time.Millisecond)
	}
	i.wantHealth(t, "a long backup", "late", "late", "late")
	n.hook.wantLate(t, "a long backup", "A", "B", "B", "C", "C")
}

// One cause, the NAS that was off, must not send an alert about each plan that is made up for anyway.
func TestPlansThatAreMadeUpForAfterAStartSendNoLateAlert(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, script, "AB")
	n.next(t, "work")
	i.backUp(t, 1)
	i.backUp(t, 2)
	release := n.hold(t)
	defer release()
	n.next(t, "hold work")
	i = n.restart(5 * day)
	i.wantHealth(t, "while the first is made up for", "late", "late")
	n.hook.wantLate(t, "while the first is made up for")
	release()
	i.settle(t, 2)
	i.wantHealth(t, "afterwards", "healthy", "healthy")
	n.hook.wantLate(t, "afterwards")

	n.next(t, "break")
	i = n.restart(5 * day)
	i.settle(t, 2)
	i.wantHealth(t, "while a retry waits", "late", "late")
	n.hook.wantLate(t, "while a retry waits")
	for range 3 {
		i.advance(t, c, time.Hour)
		i.settle(t, 2)
	}
	i.advance(t, c, time.Minute)
	n.hook.wantLate(t, "when no retry is left", "A", "B")
}

// A day has 23 or 25 hours when clocks change.
func TestClockChangesMakeNoPlanLate(t *testing.T) {
	t.Parallel()
	for name, start := range map[string]string{"forward": "2030-03-30T03:04:00+01:00", "back": "2030-10-26T03:04:00+02:00"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			zone, err := time.LoadLocation("Europe/Berlin")
			if err != nil {
				t.Fatal(err)
			}
			at, err := time.Parse(time.RFC3339, start)
			if err != nil {
				t.Fatal(err)
			}
			c := &clock{now: at.In(zone)}
			n, i := nightlies(t, c, "", "A")
			i.backUp(t, 1)
			n.unmount("A")
			to := func(clock string) {
				t.Helper()
				want, _ := time.ParseInLocation("2006-01-02 15:04", at.AddDate(0, 0, 1).Format("2006-01-02 ")+clock, zone)
				i.advance(t, c, want.Sub(c.Now()))
			}
			to("15:03")
			i.settle(t, 1)
			i.wantHealth(t, "a minute early", "failed")
			to("15:05")
			i.wantHealth(t, "in time", "late")
			n.hook.wantLate(t, "in time", "A")
		})
	}
}

// The email got through, the webhook didn't, and then Rusticle was restarted.
func TestALateAlertIsNotRepeatedToAChannelThatAcceptedIt(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, "", "A")
	n.unmount("A")
	late := func() (emails int) {
		for _, e := range n.aws.sent() {
			if e.subject == "Rusticle: a backup is late" {
				emails++
			}
		}
		return emails
	}
	i.advance(t, c, toLate)
	i.settle(t, 1)
	waitFor(t, "the alert about the failed run", func() bool { return len(n.hook.events("run")) == 1 })
	n.hook.answer(500)
	i.advance(t, c, time.Minute)
	waitFor(t, "the email", func() bool { return late() == 1 })
	waitFor(t, "the refusal under the bell", func() bool {
		return strings.Contains(i.attention(t), "“A is late”, was not accepted: it answered 500")
	})
	n.hook.answer(200)
	posts := len(n.hook.events("late"))
	i = n.restart(time.Minute)
	waitFor(t, "the webhook to get it again", func() bool { return len(n.hook.events("late")) == posts+1 })
	i.advance(t, c, 2*time.Hour)
	time.Sleep(1500 * time.Millisecond)
	if e, p := late(), len(n.hook.events("late")); e != 1 || p != posts+1 {
		t.Errorf("%d emails and %d posts, want 1 and %d", e, p, posts+1)
	}
	// Another address hasn't heard of it, as with failed runs.
	second := startReceiver(t)
	i.setWebhook(t, second.address)
	i.advance(t, c, time.Minute)
	waitFor(t, "the new webhook", func() bool { return fmt.Sprint(second.events("late")) == "[A]" })
	if e := late(); e != 1 {
		t.Errorf("%d emails, want 1", e)
	}
}

// TestEveryUnhealthyConditionShowsAndAlerts lists what can be wrong, one at a time, after a first good backup of
// a nightly plan "A". A new condition needs a new row here.
func TestEveryUnhealthyConditionShowsAndAlerts(t *testing.T) {
	t.Parallel()
	type install struct {
		*nightlyInstall
		*instance
		c *clock
	}
	backUp := func(do string) func(t *testing.T, x *install) {
		return func(t *testing.T, x *install) {
			x.next(t, do)
			x.instance.backUp(t, 1)
		}
	}
	// aws changes what AWS says, and reads it.
	aws := func(change func(a *standIn)) func(t *testing.T, x *install) {
		return func(t *testing.T, x *install) {
			x.aws.set(func() { change(x.aws) })
			x.refresh(t)
		}
	}
	// copies changes what happens to the settings copy, then a setting.
	copies := func(change func(o *settingsObject)) func(t *testing.T, x *install) {
		return func(t *testing.T, x *install) {
			x.waitForCopy(t, "saved")
			x.aws.set(func() { change(&x.aws.settings) })
			x.api(t, "PUT", "/api/upload-limit", map[string]int{"mbit": 40}, nil)
			x.waitForCopy(t, "failed")
		}
	}
	for _, row := range []struct {
		name  string
		cause func(t *testing.T, x *install)
		plan  string // its health
		bell  string // the titles
		alert string // the event, and the result of a run
	}{
		{"nothing", func(t *testing.T, x *install) {}, "healthy", "", ""},
		{"failed run", backUp("fail upload-denied"), "failed", "A: the latest backup failed", "run failed"},
		{"failed run that is tried again", backUp("break"), "failed", "A: the latest backup failed", ""},
		{"run with warnings", backUp("skip a"), "onTimeWithWarnings", "", "run succeededWithWarnings"},
		{"missing folder", func(t *testing.T, x *install) {
			x.unmount("A")
			x.instance.backUp(t, 1)
		}, "failed", "A: the latest backup failed", "run failed"},
		{"empty folder", func(t *testing.T, x *install) {
			folder := filepath.Join(x.options.SourceDir, "A")
			numbered(t, folder, 1, 20)
			backUp("work")(t, x)
			clearFolder(t, folder)
			x.instance.backUp(t, 1)
		}, "failed", "A: the latest backup failed", "run failed"},
		{"large drop in files", func(t *testing.T, x *install) {
			folder := filepath.Join(x.options.SourceDir, "A")
			numbered(t, folder, 1, 20)
			backUp("work")(t, x)
			clearFolder(t, folder)
			numbered(t, folder, 1, 2)
			x.instance.backUp(t, 1)
		}, "onTimeWithWarnings", "A: a large drop in files", "run succeededWithWarnings"},
		{"interrupted run", func(t *testing.T, x *install) {
			t.Cleanup(x.hold(t))
			x.next(t, "hold work")
			x.startRun(t, 1)
			x.instance = x.restart(time.Minute)
		}, "interrupted", "A: the latest backup was interrupted", "run interrupted"},
		{"stalled run", func(t *testing.T, x *install) {
			x.pipe(t)
			x.startRun(t, 1)
			time.Sleep(500 * time.Millisecond)
			x.advance(t, x.c, time.Minute)
			time.Sleep(1500 * time.Millisecond)
			x.advance(t, x.c, time.Hour+time.Minute)
		}, "stalled", "A: the backup makes no progress", "stalled"},
		{"container that doesn't start again", func(t *testing.T, x *install) {
			d := startDocker(t, running("db"))
			d.answers["start db"] = 500
			x.stops(t, d, 1, "db")
			backUp("work")(t, x)
		}, "healthy", "A: the container db did not start again", "containers"},
		{"late plan", func(t *testing.T, x *install) {
			x.startRun(t, 1)
			x.finish(t, 2)
			x.unmount("A")
			x.jump(t, x.c, toLate+time.Minute, 1)
		}, "late", "A is late", "run failed, late"},
		{"no enabled plan", func(t *testing.T, x *install) {
			x.edit(t, 1, map[string]bool{"enabled": false})
		}, "disabled", "No plan is enabled", ""},
		{"no plan often enough for the alarm", func(t *testing.T, x *install) {
			x.edit(t, 1, map[string]any{"schedule": schedule{new(2), "02:00"}})
		}, "healthy", "No plan runs often enough for the missed-backup alarm", ""},
		{"window as short as the interval", aws(func(a *standIn) { a.window = 24 }), "healthy", "No plan runs often enough for the missed-backup alarm", ""},
		{"alarm off", aws(func(a *standIn) { a.alarmOff = true }), "healthy", "The missed-backup alarm is off", "alarm"},
		{"alarm deleted", aws(func(a *standIn) { a.noAlarm = true }), "healthy", "The missed-backup alarm is off", "alarm"},
		{"alarm without the topic", aws(func(a *standIn) { a.topic = "arn:aws:sns:eu-north-1:123456789012:other" }), "healthy", "The missed-backup alarm is off, Alerts by email fail", "alarm"},
		{"address not confirmed", aws(func(a *standIn) { a.confirmed, a.pending = 0, 1 }), "healthy", "The address for AWS alerts is not confirmed", "address"},
		{"address that expired", aws(func(a *standIn) { a.confirmed = 0 }), "healthy", "The address for AWS alerts is not confirmed", "address"},
		{"second address not confirmed", aws(func(a *standIn) { a.pending = 1 }), "healthy", "The address for AWS alerts is not confirmed", "address"},
		{"alarm that fires", func(t *testing.T, x *install) {
			x.advance(t, x.c, 2*time.Hour)
			aws(func(a *standIn) { a.firing = true })(t, x)
		}, "healthy", "The missed-backup alarm is firing", ""}, // AWS sends an email itself
		{"alarm that has not noticed the backup yet", aws(func(a *standIn) { a.firing = true }), "healthy", "", ""},
		{"settings copy that can't be saved for now", copies(func(o *settingsObject) { o.refuses = "AccessDenied" }), "healthy", "The settings copy is not saved", ""},
		{"settings copy that something else changed", copies(func(o *settingsObject) { o.data = []byte("junk") }), "healthy", "The settings copy is not saved", "settings"},
		{"webhook that refuses", func(t *testing.T, x *install) {
			x.hook.answer(500)
			backUp("skip a")(t, x)
		}, "onTimeWithWarnings", "Alerts by webhook fail", "run succeededWithWarnings"},
		{"readable key file", func(t *testing.T, x *install) {
			if err := os.Chmod(x.keyFile, 0o644); err != nil {
				t.Fatal(err)
			}
		}, "healthy", "The encryption key file is not private", ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			t.Parallel()
			c := newClock()
			n, i := nightlies(t, c, `if [ $backup ] && [ -p "$(dirname "$0")/pipe" ]; then read -r go <"$(dirname "$0")/pipe"; fi; `+script, "A")
			x := &install{n, i, c}
			backUp("work")(t, x)
			row.cause(t, x)
			x.advance(t, c, time.Minute)
			x.wantHealth(t, "afterwards", row.plan)
			titles := func() string {
				u, _ := x.follow(t)()
				var titles []string
				for _, a := range u.Attention {
					titles = append(titles, a.Title)
				}
				return strings.Join(titles, ", ")
			}
			sent := func() string {
				var events []string
				for _, a := range n.hook.alerts() {
					events = append(events, strings.TrimSpace(a.Event+" "+a.Result))
				}
				return strings.Join(slices.Compact(events), ", ")
			}
			waitFor(t, fmt.Sprintf("%q under the bell", row.bell), func() bool { return titles() == row.bell })
			waitFor(t, fmt.Sprintf("the alert %q", row.alert), func() bool { return sent() == row.alert })
			time.Sleep(500 * time.Millisecond)
			if got := titles(); got != row.bell {
				t.Errorf("under the bell = %s, want %q", got, row.bell)
			}
			if got := sent(); got != row.alert {
				t.Errorf("alerts = %s, want %q", got, row.alert)
			}
		})
	}
	t.Run("database that can't be written", func(t *testing.T) {
		t.Parallel()
		// It alone makes the whole service unhealthy. TestNothingRunsWhileTheDatabaseCannotBeWrittenAndTheAlertIsSent checks the alert.
		c := newClock()
		n, i := nightlies(t, c, "", "A")
		i.backUp(t, 1)
		lock(t, n.options)
		i.api(t, "POST", "/api/plans/1/runs", nil, nil)
		if u, _ := i.follow(t)(); u.Status != "unhealthy" {
			t.Errorf("status = %s", u.Status)
		}
		waitFor(t, "the alert", func() bool { return len(n.hook.events("database")) == 1 })
	})
}

// refresh reads the values from AWS as the button does.
func (i *instance) refresh(t *testing.T) {
	t.Helper()
	if status := i.api(t, "POST", "/api/connection/refresh", nil, nil); status != 204 {
		t.Fatalf("refresh = %d", status)
	}
}

// A new alarm fires until the first backup, and is off by default.
func TestTheAlarmMattersFromTheFirstGoodBackupUntilItIsOnAndConfirmed(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, script, "A")
	n.aws.set(func() { n.aws.alarmOff, n.aws.firing, n.aws.confirmed, n.aws.pending = true, true, 0, 1 })
	i.refresh(t)
	n.next(t, "fail upload-denied")
	i.backUp(t, 1)
	i.advance(t, c, time.Minute)
	i.wantHealth(t, "after a failed backup", "failed")
	about := func(what string) (found []string) {
		u, _ := i.follow(t)()
		for _, a := range u.Attention {
			if strings.Contains(a.Title, "larm") || strings.Contains(a.Title, "address") {
				found = append(found, a.Title)
			}
		}
		return found
	}
	if got := about("before"); got != nil {
		t.Errorf("before a backup succeeded = %v", got)
	}
	n.next(t, "work")
	i.backUp(t, 1)
	i.advance(t, c, time.Minute)
	waitFor(t, "both alerts", func() bool { return len(n.hook.events("alarm")) == 1 && len(n.hook.events("address")) == 1 })
	if got := about("after"); len(got) != 2 {
		t.Errorf("after the first good backup = %v", got)
	}

	// Nobody presses a button: the daily read finds out, and also when it is turned off later.
	n.aws.set(func() { n.aws.alarmOff, n.aws.firing, n.aws.confirmed, n.aws.pending = false, false, 1, 0 })
	i.advance(t, c, day)
	waitFor(t, "the daily check", func() bool { return about("a day later") == nil })
	i.advance(t, c, time.Minute)
	time.Sleep(1500 * time.Millisecond) // for the schedule to see that it is over
	n.aws.set(func() { n.aws.alarmOff = true })
	i.advance(t, c, day)
	waitFor(t, "the next daily check", func() bool { return len(about("two days later")) == 1 })
	i.advance(t, c, time.Minute)
	waitFor(t, "a new alert", func() bool { return len(n.hook.events("alarm")) == 2 })
	i.advance(t, c, day)
	time.Sleep(1500 * time.Millisecond)
	if a, b := len(n.hook.events("alarm")), len(n.hook.events("address")); a != 2 || b != 1 {
		t.Errorf("%d and %d alerts, want nothing new", a, b)
	}
}

func TestValuesFromAWSAreReadDailyAndKeptWhenAReadFails(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, "", "A")
	first := c.Now()
	reads := func() int {
		n.aws.mu.Lock()
		defer n.aws.mu.Unlock()
		return n.aws.alarmReads
	}
	window := func() limit { return i.send(t, "GET", "/api/connection", nil).Limits["missedBackupHours"] }
	quiet := func(what string, want int) {
		t.Helper()
		time.Sleep(1500 * time.Millisecond)
		if got := reads(); got != want {
			t.Fatalf("%s: AWS was asked %d times, want %d", what, got, want)
		}
	}
	was := reads()
	i.advance(t, c, 23*time.Hour)
	quiet("before a day", was)
	n.aws.set(func() { n.aws.refused = []string{"DescribeAlarms"} })
	i.advance(t, c, time.Hour)
	waitFor(t, "the failed read to show", func() bool { return window().Failed })
	if l := window(); !slices.Equal(l.Values, []int{30}) || !l.ReadAt.Equal(first) {
		t.Errorf("after a failed read = %+v, want the value from %v", l, first)
	}
	was = reads()
	i.advance(t, c, 14*time.Minute)
	quiet("before the next try", was)
	n.aws.set(func() { n.aws.refused, n.aws.window = nil, 48 })
	i.advance(t, c, time.Minute)
	waitFor(t, "the next try", func() bool { return !window().Failed })
	if l := window(); !slices.Equal(l.Values, []int{48}) || !l.ReadAt.Equal(c.Now()) {
		t.Errorf("after the next try = %+v", l)
	}

	// On request, also right after another one.
	n.aws.set(func() { n.aws.window = 72 })
	i.refresh(t)
	if l := window(); !slices.Equal(l.Values, []int{72}) {
		t.Errorf("after a request = %+v", l)
	}
}

func TestOpeningThePageStartsNothing(t *testing.T) {
	t.Parallel()
	c := newClock()
	n, i := nightlies(t, c, "", "AB")
	i.backUp(t, 1)
	calls := func() int {
		n.aws.mu.Lock()
		defer n.aws.mu.Unlock()
		return n.aws.calls
	}
	time.Sleep(1500 * time.Millisecond)
	ran, asked := n.arguments(t), calls()
	for range 3 {
		for _, path := range []string{"/", "/api/session", "/api/plans", "/api/connection", "/api/alerts", "/api/runs", "/api/upload-limit"} {
			if a := i.send(t, "GET", path, nil); a.status != 200 {
				t.Errorf("%s = %d", path, a.status)
			}
		}
		i.follow(t)()
	}
	time.Sleep(1500 * time.Millisecond)
	if got := n.arguments(t); got != ran {
		t.Errorf("rustic was started: %s", strings.TrimPrefix(got, ran))
	}
	if got := calls(); got != asked {
		t.Errorf("AWS was asked %d times", got-asked)
	}
}
