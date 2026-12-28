package service

import (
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

// followSchedules queues each enabled plan when its time comes, until the service stops. Times that
// passed while Rusticle was stopped are not made up for.
func (s *Service) followSchedules() {
	last := s.now()
	ran := map[int64]time.Time{} // when each plan last joined the queue
	_, _, err := s.startNext()   // what waited when Rusticle stopped
	for {
		pause := time.Second
		if err != nil && err != errStopping {
			s.log.Printf("the next backup can't start yet: %v", err)
			pause = 10 * time.Second
		}
		select {
		case <-time.After(pause):
		case <-s.runsContext.Done():
			return
		}
		// Schedules name whole minutes, so the database is read only once in each.
		now := s.now()
		if now.Truncate(time.Minute).Equal(last.Truncate(time.Minute)) && err == nil {
			continue
		}
		if last.Sub(now) > time.Hour {
			clear(ran) // the clock was far off, so what it said means nothing
		}
		var plans []plan
		if plans, err = s.db.plans(); err != nil {
			continue
		}
		var due []int64
		for _, p := range plans {
			// After a small correction, the clock passes the same time again.
			if next := p.Schedule.next(last); p.Enabled && !next.After(now) && next.After(ran[p.ID]) {
				due = append(due, p.ID)
			}
		}
		if _, _, err = s.startNext(due...); err == nil {
			last = now
			for _, id := range due {
				ran[id] = now
			}
		}
	}
}
