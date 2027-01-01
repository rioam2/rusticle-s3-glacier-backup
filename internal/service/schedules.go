package service

import (
	"slices"
	"time"
)

// schedule is when a plan repeats, in the container's time zone.
type schedule struct {
	Day  *int   `json:"day"`  // 0 is Sunday, nil is every day
	Time string `json:"time"` // such as 02:00
}

var nightly = schedule{Time: "02:00"}

const clockTime = "15:04"

// problem says what is wrong with a schedule, if anything is.
func (s schedule) problem() string {
	if at, err := time.Parse(clockTime, s.Time); err != nil || at.Format(clockTime) != s.Time {
		return "Enter a time, such as 02:00."
	}
	if s.Day != nil && (*s.Day < 0 || *s.Day > 6) {
		return "Choose a day of the week."
	}
	return ""
}

// next is the first time after t that the schedule names, in the time zone of t. When clocks go
// back, the hour that repeats counts once.
func (s schedule) next(t time.Time) time.Time {
	at, _ := time.Parse(clockTime, s.Time)
	for n := -1; ; n++ { // yesterday's time may have moved into today, when clocks went forward around midnight
		in := func(zone *time.Location) time.Time {
			return time.Date(t.Year(), t.Month(), t.Day()+n, at.Hour(), at.Minute(), 0, 0, zone)
		}
		if s.Day != nil && int(in(time.UTC).Weekday()) != *s.Day {
			continue
		}
		next := in(t.Location())
		if next.Format(clockTime) != s.Time {
			// Clocks go forward past this time. Go may then pick an hour too early, so count from the old offset.
			_, offset := next.Add(-24 * time.Hour).Zone()
			next = in(time.FixedZone("", offset)).In(t.Location())
		}
		if next.After(t) {
			return next
		}
	}
}

// retryDelays are the waits before each retry of a failed backup. None is longer than maxDelay. The UI knows how
// many there are as maxRetries, and a browser test counts them.
var retryDelays = []time.Duration{5 * time.Minute, 15 * time.Minute, maxDelay}

const maxDelay = time.Hour

// onTime is how late a plan that stops containers may start, unless it is set to run late. After that, its time
// counts as missed. The form and the guide say how long it is.
const onTime = 5 * time.Minute

// isDue says whether a wait is over. One that would take longer than any is from when the clock was wrong.
func isDue(at, now time.Time) bool { return !at.After(now) || at.Sub(now) > maxDelay }

// followSchedules queues each enabled plan when its time comes, until the service stops. A plan whose times
// passed while Rusticle was stopped is queued at once, however many they were, unless it stops containers.
func (s *Service) followSchedules() {
	// Without the reading of the monotonic clock, which corrections of the clock don't move.
	wall := func() time.Time { return s.now().Round(0) }
	last := wall()
	ran := map[int64]time.Time{} // when each plan last joined the queue
	var err error                // errors are logged where they are first noticed
	for first := true; ; first = false {
		if !first {
			pause := time.Second
			if err != nil {
				pause = 10 * time.Second
			}
			select {
			case <-time.After(pause):
			case <-s.runsContext.Done():
				return
			}
		}
		// Schedules name whole minutes, so the database is read only once in each.
		now := wall()
		if now.Truncate(time.Minute).Equal(last.Truncate(time.Minute)) && err == nil && !first {
			continue
		}
		if last.Sub(now) > time.Hour {
			clear(ran) // the clock was far off, so what it said means nothing
		} else if now.Sub(last) > 7*24*time.Hour {
			last = now // the same, or a long sleep. Then the plans still know what they missed
		}
		s.checkProgress()
		var plans []plan
		if plans, err = s.db.plans(); err != nil {
			s.noteDatabase(err)
			continue
		}
		// Those that stop containers go first, because the others can wait.
		slices.SortStableFunc(plans, func(a, b plan) int { return min(len(b.Containers), 1) - min(len(a.Containers), 1) })
		var due []joining
		for _, p := range plans {
			from := last
			if seen := time.Unix(p.seen, 0).In(now.Location()); seen.Before(last) {
				from = seen
			}
			if earliest := now.Add(-onTime); len(p.Containers) > 0 && from.Before(earliest) {
				from = earliest // nothing may go down in the daytime because a time was missed at night
			}
			// After a small correction, the clock passes the same time again.
			if next := p.Schedule.next(from); p.Enabled && !next.After(now) && next.After(ran[p.ID]) {
				due = append(due, joining{p.ID, new(next.Unix())})
			} else if p.retryAt != nil && isDue(time.Unix(*p.retryAt, 0), now) {
				due = append(due, joining{p.ID, p.retryAt})
			}
		}
		if _, _, err = s.startNext(false, due...); err == nil {
			last = now
			for _, j := range due {
				ran[j.plan] = now
			}
			if err = s.checkWrites(); err == nil {
				err = s.tellConcerns()
			}
		}
	}
}
