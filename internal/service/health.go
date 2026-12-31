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
	days := 1
	if p.Schedule.Day != nil {
		days = 7
	}
	// By the calendar, because a day has 23 or 25 hours when clocks change.
	return !now.After(time.Unix(from, 0).In(now.Location()).AddDate(0, 0, days).Add(lateGrace))
}

// upToDate says whether the last good backup is fresh. One from after now doesn't count: the clock was wrong then.
func (p plan) upToDate(now time.Time) bool {
	return p.LastSnapshotAt != nil && time.Unix(*p.LastSnapshotAt, 0).Sub(now) < lateGrace && p.fresh(*p.LastSnapshotAt, now)
}

// late leaves out a first backup that is running, because it can take days and nothing gets out of date meanwhile.
func (p plan) late(now time.Time) bool {
	return p.Enabled && !p.upToDate(now) && !p.fresh(p.scheduled, now) && (p.LastSnapshotAt != nil || !p.running)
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
		if !p.late(now) {
			continue
		}
		why, err := s.whyLate(p)
		if err != nil {
			return nil, err
		}
		// After the NAS was off, every plan is late, but is made up for at once. That needs no alert unless it takes long.
		all = append(all, concern{attentionItem{p.Name + " is late", why}, "late", p.ID, p.Name, p.trying(now)})
	}
	return all, nil
}

func (s *Service) whyLate(p plan) (string, error) {
	text := "No backup of this plan has succeeded yet. Nothing is stored for it."
	if p.LastSnapshotAt != nil {
		text = fmt.Sprintf("No backup of this plan has succeeded since %s. %s", utc(time.Unix(*p.LastSnapshotAt, 0)), storedSafe)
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
	case p.QueuedAt != nil && len(running) > 0:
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
		s.notify(alert{Event: c.event, Plan: c.name, plan: c.plan, Title: c.Title, Text: c.Text}, accepted)
	}
	for _, n := range s.notices {
		if n.lasting() && !n.over && !open(n.Event, n.plan) {
			s.over(n.Event, n.plan, n.Title+", but no longer", fmt.Sprintf("This is over since %s. %s", utc(s.now()), storedSafe))
		}
	}
	for t := range known {
		if !open(t.event, t.plan) {
			if _, err := s.db.Exec("DELETE FROM told WHERE event = ? AND plan = ?", t.event, t.plan); err != nil {
				return err
			}
		}
	}
	return nil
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
