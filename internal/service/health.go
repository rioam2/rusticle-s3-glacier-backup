package service

import (
	"fmt"
	"slices"
	"time"
)

// This file decides what needs attention besides single runs, which is what goes on until something changes.

// lateGrace is how long after its interval a plan is late. README.md explains the choice.
const lateGrace = 12 * time.Hour

// fresh says whether a backup from a time is still within the plan's interval and the grace period.
func (p plan) fresh(from int64, now time.Time) bool {
	// By the calendar, because a day has 23 or 25 hours when clocks change.
	return !now.After(time.Unix(from, 0).In(now.Location()).AddDate(0, 0, p.days()).Add(lateGrace))
}

// days is the plan's interval.
func (p plan) days() int {
	if p.Schedule.Day != nil {
		return 7
	}
	return 1
}

// upToDate says whether the last backup that succeeded is fresh, with a large drop in files or not. One from after now doesn't count: the clock was wrong then.
func (p plan) upToDate(now time.Time) bool {
	return p.LastBackupAt != nil && time.Unix(*p.LastBackupAt, 0).Sub(now) < lateGrace && p.fresh(*p.LastBackupAt, now)
}

// late leaves out a first backup that is running, because it can take days and nothing gets out of date meanwhile.
func (p plan) late(now time.Time) bool {
	return p.Enabled && !p.upToDate(now) && !p.fresh(p.scheduled, now) && (p.LastBackupAt != nil || !p.running)
}

// trying says whether a backup that may end the lateness began or joined the queue not long ago.
func (p plan) trying(now time.Time) bool {
	began := p.seen
	if p.QueuedAt != nil {
		began = *p.QueuedAt
	} else if !p.running && p.retryAt == nil {
		return false
	}
	return now.Sub(time.Unix(began, 0)) < lateGrace
}

// health is what the overview says about a plan. Only "healthy" means that its latest backup worked, without
// warnings, and is on time.
func (p plan) health(now time.Time, stalled bool) string {
	switch {
	case !p.Enabled:
		return "disabled"
	case p.late(now):
		return "late"
	case stalled:
		return "stalled"
	case p.lastResult == "":
		return "noBackupYet"
	case p.lastResult == "failed", p.lastResult == "interrupted":
		return p.lastResult
	case !p.upToDate(now): // the schedule is newer than the last backup
		return "waiting"
	case p.lastResult == "succeededWithWarnings":
		return "onTimeWithWarnings"
	}
	return "healthy"
}

// concern is something that needs attention until it is over.
type concern struct {
	attentionItem
	event  string // as in an alert
	plan   int64  // 0 if it is about the whole install
	name   string // the plan's
	run    int64  // the run that caused it, or 0
	silent bool   // it sends no alert, or not yet
}

// concerns are what the bell and the overview show, and what sends alerts.
func (s *Service) concerns() (all []concern, err error) {
	now := s.now()
	plans, err := s.db.plans()
	if err != nil {
		return nil, err
	}
	for _, p := range plans {
		if p.Drop != nil {
			all = append(all, concern{event: "run", plan: p.ID, name: p.Name, silent: true, attentionItem: attentionItem{p.Name + ": a large drop in files",
				"Retention removes none of the plan's snapshots until you confirm the drop or a later backup has the files. " + storedSafe + " Open the plan to see it, and check that every disk is mounted."}})
		}
		down, err := s.containersConcern(p)
		if err != nil {
			return nil, err
		}
		if down != nil {
			all = append(all, *down)
		}
		latest, err := s.db.runs("plan = ? AND result <> 'cancelled' ORDER BY id DESC LIMIT 1", p.ID)
		if err != nil {
			return nil, err
		}
		// Runs send alerts of their own.
		c := concern{event: "run", plan: p.ID, name: p.Name, silent: true}
		switch p.health(now, len(latest) > 0 && s.stalledSince(latest[0].ID) != nil) {
		case "late":
			why, err := s.whyLate(p)
			if err != nil {
				return nil, err
			}
			// After the NAS was off, every plan is late, but is made up for at once. That needs no alert unless it takes long.
			c.attentionItem, c.event, c.silent = attentionItem{p.Name + " is late", why}, "late", p.trying(now)
		case "stalled":
			c.attentionItem = attentionItem{p.Name + ": the backup makes no progress", "Other backups wait until it ends. " + storedSafe + " Open the plan to see it, and cancel it if it doesn't go on."}
		case "failed":
			c.attentionItem = attentionItem{p.Name + ": the latest backup failed", storedSafe + " Open the plan to see why, and what to do."}
		case "interrupted":
			c.attentionItem = attentionItem{p.Name + ": the latest backup was interrupted", storedSafe + " Open the plan to see whether it runs again."}
		default:
			continue
		}
		all = append(all, c)
	}
	aws, err := s.awsConcerns(plans)
	all = append(all, aws...)
	if err != nil {
		return all, err
	}
	c, err := s.copyConcern()
	if c != nil {
		all = append(all, *c)
	}
	return all, err
}

// awsConcerns are about the alarm that AWS sends when the whole NAS goes quiet. It uses the values that were read last.
func (s *Service) awsConcerns(plans []plan) (all []concern, err error) {
	limits, err := s.db.limits()
	if err != nil {
		return nil, err
	}
	add := func(event string, silent bool, title, text string) {
		all = append(all, concern{attentionItem: attentionItem{title, text}, event: event, silent: silent})
	}
	if window := limits["missedBackupHours"].Values; window != nil && len(plans) > 0 {
		shortest := 0 // hours between backups
		for _, p := range plans {
			if hours := 24 * p.days(); p.Enabled && (shortest == 0 || hours < shortest) {
				shortest = hours
			}
		}
		// A backup that ends a little later than the last one would already be too late, so equal isn't enough.
		if fires := fmt.Sprintf("The missed-backup alarm on AWS fires after %d hours without a new snapshot from any plan. ", window[0]); shortest == 0 {
			add("window", true, "No plan is enabled", fires+"Nothing is backed up until you enable a plan. "+storedSafe)
		} else if shortest >= window[0] {
			fix := "Let one plan run every day."
			if shortest == 24 {
				fix = "Raise missed_backup_window_hours in Terraform, for example to 48."
			}
			add("window", true, "No plan runs often enough for the missed-backup alarm", fires+
				fmt.Sprintf("Your most frequent enabled plan runs every %d hours, so the alarm would also fire when nothing is wrong. ", shortest)+fix)
		}
	}
	last, err := s.db.lastSuccess()
	if err != nil || last == nil {
		return all, err // a new alarm is off, and fires until the first backup
	}
	const again = " Then refresh the values from AWS on the overview."
	switch alarm := limits["missedBackupAlarm"]; {
	case alarm.Values == nil && alarm.Failed:
		add("alarm", true, "Rusticle can't see whether the missed-backup alarm is on", "It could not be read from AWS yet. Rusticle tries again by itself. If this stays, test the connection in Settings.")
		return all, nil
	case alarm.Values == nil: // it is read in a moment
		return all, nil
	case alarm.Values[0] == 0:
		add("alarm", false, "The missed-backup alarm is off", "If this NAS stops working, nobody tells you that backups stopped. Set missed_backup_alarm_enabled = true in Terraform and run “terraform apply”."+again)
	case alarm.Values[1] == 1 && alarm.ReadAt.Sub(time.Unix(*last, 0)) > alarmDelay:
		add("alarm", true, "The missed-backup alarm is firing", fmt.Sprintf("On %s, AWS had seen no new snapshot from any plan for too long. It ends by itself after the next good backup.", utc(*alarm.ReadAt)))
	}
	switch addresses := limits["alertAddresses"]; {
	case addresses.Values == nil && addresses.Failed:
		add("address", true, "Rusticle can't see whether the address for AWS alerts is confirmed", "It could not be read from AWS yet. Rusticle tries again by itself. If this stays, test the connection in Settings.")
	case addresses.Values != nil && (addresses.Values[0] == 0 || addresses.Values[1] > 0):
		add("address", false, "The address for AWS alerts is not confirmed", "AWS sends no alerts to it until you click the link in the email “AWS Notification - Subscription Confirmation”. If the link is gone or no longer works, run “terraform apply -replace=aws_sns_topic_subscription.alert_email” to get a new one."+again)
	}
	return all, nil
}

// alarmDelay is how long the alarm may take to notice a new snapshot.
const alarmDelay = time.Hour

func (s *Service) whyLate(p plan) (string, error) {
	text := "No backup of this plan has succeeded yet. Nothing is stored for it."
	if p.LastBackupAt != nil {
		text = fmt.Sprintf("No backup of this plan has succeeded since %s. %s", utc(time.Unix(*p.LastBackupAt, 0)), storedSafe)
	}
	running, err := s.db.running()
	if err != nil {
		return "", err
	}
	latest, err := s.db.runs("plan = ? ORDER BY id DESC LIMIT 1", p.ID)
	if err != nil {
		return "", err
	}
	switch {
	case p.running:
		return text + " A backup is running now. Wait for it to finish, unless it makes no progress.", nil
	case p.QueuedAt != nil && p.SkipsAt == nil && len(running) > 0:
		return text + fmt.Sprintf(" It waits for the backup of %s to finish, and then starts by itself.", running[0].Name), nil
	case len(latest) > 0 && latest[0].Problem != nil:
		return text + fmt.Sprintf(" The latest backup says: “%s”. Open the plan in Rusticle to see what to do.", latest[0].Problem.Title), nil
	}
	return text + " Open the plan in Rusticle and run it.", nil
}

// told is about one concern.
type told struct {
	event string
	plan  int64
}

// tellConcerns sends an alert about each new concern, and forgets those that are over.
func (s *Service) tellConcerns() error {
	// A schedule from after now is from when the clock was wrong, so its plan would not be late for as long.
	now := s.now()
	if _, err := s.db.Exec("UPDATE plans SET scheduled_at = ? WHERE scheduled_at > ?", now.Unix(), now.Add(lateGrace).Unix()); err != nil {
		return err
	}
	concerns, err := s.concerns()
	if err != nil {
		return err
	}
	webhook, err := s.db.webhook()
	if err != nil {
		return err
	}
	s.watch.Lock()
	defer s.watch.Unlock()
	// Read with the lock held, because a notice goes right after it was saved here.
	known, err := s.db.told()
	if err != nil {
		return err
	}
	open := func(event string, plan int64) bool {
		return slices.ContainsFunc(concerns, func(c concern) bool { return c.event == event && c.plan == plan })
	}
	for _, c := range concerns {
		accepted := known[told{c.event, c.plan}]
		if accepted == nil {
			accepted = map[string]bool{}
		}
		waits := slices.ContainsFunc(s.notices, func(n *notice) bool { return n.Event == c.event && n.plan == c.plan && !n.over })
		if c.silent || waits || accepted["email"] && (accepted["webhook"] || webhook == nil) {
			continue
		}
		s.notify(alert{Event: c.event, Plan: c.name, plan: c.plan, Run: c.run, Title: c.Title, Text: c.Text}, accepted)
	}
	for _, n := range s.notices {
		// Nobody knows when the user has started a container.
		if n.lasting() && !n.over && n.Event != containersEvent && !open(n.Event, n.plan) {
			s.over(n.Event, n.plan, "No longer a problem: "+n.Title, fmt.Sprintf("This is over since %s. %s", utc(s.now()), storedSafe))
		}
	}
	for t := range known {
		// What is known about containers may still have to be saved. saveStops forgets who was told.
		if t.event != containersEvent && !open(t.event, t.plan) {
			if _, err := s.db.Exec("DELETE FROM told WHERE event = ? AND plan = ?", t.event, t.plan); err != nil {
				return err
			}
		}
	}
	return nil
}

// lastSuccess is when the latest snapshot of any plan was finished, or nil.
func (s *store) lastSuccess() (at *int64, err error) {
	err = s.QueryRow("SELECT max(ended_at) FROM runs WHERE snapshot IS NOT NULL").Scan(&at)
	return at, err
}

// told says which channels know of which concern.
func (s *store) told() (map[told]map[string]bool, error) {
	rows, err := s.Query("SELECT event, plan, channel FROM told")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := map[told]map[string]bool{}
	for rows.Next() {
		var t told
		var channel string
		if err := rows.Scan(&t.event, &t.plan, &channel); err != nil {
			return nil, err
		}
		if all[t] == nil {
			all[t] = map[string]bool{}
		}
		all[t][channel] = true
	}
	return all, rows.Err()
}

func (s *store) saveTold(event string, plan int64, channels map[string]bool) error {
	for channel := range channels {
		if _, err := s.Exec("INSERT OR IGNORE INTO told (event, plan, channel) VALUES (?, ?, ?)", event, plan, channel); err != nil {
			return err
		}
	}
	return nil
}
