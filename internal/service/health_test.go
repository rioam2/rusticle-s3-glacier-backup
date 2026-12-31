package service_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	n := &nightlyInstall{aws: aws, hook: hook, local: l}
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
