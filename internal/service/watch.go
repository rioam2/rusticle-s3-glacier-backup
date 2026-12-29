package service

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"
)

// This file watches over what the database can't tell: whether it can still be written, and whether the
// running backup goes on. Both end with the process, so their alerts are only kept in memory.

// stalledAfter is how long a backup may do nothing before it counts as stalled.
const stalledAfter = time.Hour

// activeRun is the backup that runs in this process.
type activeRun struct {
	id         int64
	plan       string
	unsaved    bool      // it ended, but that can't be saved yet
	moved      string    // what rustic had read and written when it was last looked at
	progressed time.Time // when that last changed
	stalled    bool
	alerted    time.Time
}

// notice is an alert that is only kept in memory.
type notice struct {
	alert
	resend
	problems map[string]string // why a channel did not accept it the last time
}

// notify sends an alert that the database doesn't know. s.watch must be locked.
func (s *Service) notify(a alert) {
	a.Install, a.Time = s.install, s.now().UTC()
	s.notices = append(s.notices, &notice{alert: a, resend: resend{accepted: map[string]bool{}}})
	s.wakeAlerts()
}

// withdraw drops the alerts about a problem that is over. unheard says whether one had reached nobody yet.
// s.watch must be locked.
func (s *Service) withdraw(event string) (unheard bool) {
	s.notices = slices.DeleteFunc(s.notices, func(n *notice) bool {
		unheard = unheard || n.Event == event && len(n.accepted) == 0
		return n.Event == event
	})
	return unheard
}

// wrote keeps whether the database could be written or read just now. The alert about it is repeated after
// some days, and after an hour if the problem comes back, so that one that comes and goes doesn't flood anyone.
func (s *Service) wrote(err error) {
	if err != nil {
		s.db.reconnect()
	}
	s.watch.Lock()
	defer s.watch.Unlock()
	if err == nil {
		if s.unwritable != "" {
			s.log.Print("the database can be written again")
			s.unwritable, s.repeatUnwritable = "", time.Hour
			if s.withdraw("database") {
				s.repeatUnwritable = 0
			}
			s.wakeAlerts() // those about runs waited for this
		}
		return
	}
	if s.unwritable == "" {
		s.log.Printf("the database can't be used, so no backup starts: %v", err)
	}
	s.unwritable = err.Error()
	if now := s.now(); s.alertedUnwritable.IsZero() || now.Sub(s.alertedUnwritable) >= s.repeatUnwritable {
		s.alertedUnwritable, s.repeatUnwritable = now, repeatAfter
		text := "No backup starts until it can be written again. "
		if s.active != nil && s.active.unsaved {
			text += fmt.Sprintf("The backup of %s has ended, but its result can't be saved. ", s.active.plan)
		}
		s.notify(alert{Event: "database", Title: "Rusticle can't write to its database", Text: text + storedSafe +
			" Check that the disk with the config folder has free space and is not read-only. Rusticle then goes on by itself. The error was: " + s.unwritable + "."})
	}
}

// checkWrites tries to write if that failed before or a backup runs. Otherwise the disks may sleep.
func (s *Service) checkWrites() error {
	s.watch.Lock()
	// A result that can't be saved may be larger than what is tried here, so only saving it counts.
	needed := s.active == nil && s.unwritable != "" || s.active != nil && !s.active.unsaved
	s.watch.Unlock()
	if !needed {
		return nil
	}
	err := s.db.probe()
	s.wrote(err)
	return err
}

func (s *Service) setActive(r *activeRun) {
	s.watch.Lock()
	defer s.watch.Unlock()
	s.active = r
	s.withdraw("stalled")
}

// checkProgress notices when the running backup has read and sent nothing for an hour. rustic's own progress
// is no help: its text is too coarse for large backups, and asking for JSON changes how it reports errors.
func (s *Service) checkProgress() {
	s.watch.Lock()
	defer s.watch.Unlock()
	r, now := s.active, s.now()
	if r == nil || r.unsaved {
		return
	}
	moved, err := s.rustic.transferred()
	if errors.Is(err, fs.ErrPermission) {
		if r.moved == "" {
			s.log.Printf("run %d: Rusticle can't tell whether it goes on: %v", r.id, err)
		}
		moved = now.String()
	}
	if moved != r.moved {
		r.moved, r.progressed = moved, now
		if r.stalled {
			s.log.Printf("run %d goes on", r.id)
			if r.stalled = false; s.withdraw("stalled") {
				r.alerted = time.Time{}
			}
		}
		return
	}
	if now.Sub(r.progressed) < stalledAfter {
		return
	}
	if !r.stalled {
		s.log.Printf("run %d is stalled: rustic has read and sent nothing since %s", r.id, r.progressed.Format(time.DateTime))
	}
	r.stalled = true
	if r.alerted.IsZero() || now.Sub(r.alerted) >= repeatAfter {
		r.alerted = now
		s.notify(alert{Event: "stalled", Plan: r.plan, Run: r.id, Title: "A backup makes no progress",
			Text: "It has read and sent nothing for an hour. Rusticle doesn't stop it, but other backups wait until it ends. " + storedSafe +
				" Check that the folders of the plan can be opened and that this NAS reaches AWS. If the backup doesn't go on, restart the container. Rusticle then runs the plan again."})
	}
}

// stalledSince is when a run last made progress, or nil if it is not stalled.
func (s *Service) stalledSince(run int64) *int64 {
	s.watch.Lock()
	defer s.watch.Unlock()
	if s.active == nil || s.active.id != run || !s.active.stalled {
		return nil
	}
	return new(s.active.progressed.Unix())
}
