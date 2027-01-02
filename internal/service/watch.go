package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"
)

// This file watches over what the database can't tell: whether it can still be written, and whether the
// running backup goes on. Both end with the process, so their alerts are only kept in memory.

const (
	stalledAfter = time.Hour // without progress
	// failingFor is how long uploads count as failing after a try that failed. rustic makes the next one within
	// about a minute, unless it has nothing to upload for now, such as while it looks at unchanged files.
	failingFor = 30 * time.Minute
	savePause  = 10 * time.Second // between tries to save what became of a run
)

// activeRun is the backup that runs in this process.
type activeRun struct {
	id         int64
	plan       string
	uploading  context.Context // ends when the user cancels it
	cancel     context.CancelFunc
	unsaved    bool   // it ended, but that can't be saved yet
	moved      string // what rustic had read and written when it was last looked at
	arrived    int64  // how many uploads had arrived and failed by then
	failed     int64
	failing    time.Time // when an upload last failed, if none has arrived since
	progressed time.Time
	stalled    bool
	alerted    time.Time
}

// notice is an alert that is only kept in memory.
type notice struct {
	alert
	resend
	problems map[string]string // why a channel did not accept it the last time
}

// lasting says whether the database remembers who was told. See tellConcerns.
func (n *notice) lasting() bool { return n.Event != "database" && n.Event != "stalled" }

// notify sends an alert that the database doesn't know. It takes the place of an earlier one about the same
// database, run or plan that somebody still has to get. It leaves out the channels in accepted. s.watch must be locked.
func (s *Service) notify(a alert, accepted map[string]bool) {
	s.notices = slices.DeleteFunc(s.notices, func(n *notice) bool { return n.Event == a.Event && n.Run == a.Run && n.plan == a.plan })
	a.Install, a.Time = s.install, s.now().UTC()
	s.notices = append(s.notices, &notice{alert: a, resend: resend{accepted: accepted}})
	s.wakeAlerts()
}

// over rewrites the alerts about a problem that has ended, for those who didn't get them yet. waiting says whether
// there were any. s.watch must be locked.
func (s *Service) over(event string, plan int64, title, text string) (waiting bool) {
	for _, n := range s.notices {
		if n.Event == event && n.plan == plan && !n.over {
			n.Title, n.Text, n.over, waiting = title, text, true, true
		}
	}
	return waiting
}

// noteDatabase keeps whether the database could be written or read just now. The alert about it is repeated after
// some days, and after an hour if the problem comes back, so that one that comes and goes doesn't flood anyone.
func (s *Service) noteDatabase(err error) {
	if err != nil {
		s.db.reconnect()
	}
	s.watch.Lock()
	defer s.watch.Unlock()
	if err == nil {
		if s.unwritable != "" {
			s.log.Print("the database can be written again")
			s.over("database", 0, "Rusticle could not write to its database for a while", fmt.Sprintf(
				"This is over: since %s, it can write again and goes on by itself. No backup started in the meantime. %s The error was: %s.", utc(s.now()), storedSafe, s.unwritable))
			s.unwritable, s.repeatUnwritable = "", time.Hour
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
			" Check that the disk with the config folder has free space and is not read-only. Rusticle then goes on by itself. The error was: " + s.unwritable + "."}, map[string]bool{})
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
	s.noteDatabase(err)
	return err
}

func (s *Service) setActive(r *activeRun) {
	s.watch.Lock()
	defer s.watch.Unlock()
	if s.active != nil {
		s.stallOver("ended")
	}
	if r == nil {
		s.rustic.progress.reset(nil)
	} else {
		s.rustic.progress.reset(s.createLog(r.id))
	}
	s.active = r
}

// stallOver says how a stall of the running backup ended. s.watch must be locked.
func (s *Service) stallOver(how string) (waiting bool) {
	return s.over("stalled", 0, "A backup made no progress for a while", fmt.Sprintf(
		"This is over: the backup of %s %s at %s. %s", s.active.plan, how, utc(s.now()), storedSafe))
}

// checkProgress notices when the running backup has made no progress for an hour: it read and sent nothing, or
// no upload arrived although rustic kept trying, which also reads and sends. rustic's own progress is no help:
// it counts uploads that never arrive.
func (s *Service) checkProgress() {
	s.watch.Lock()
	defer s.watch.Unlock()
	r, now := s.active, s.now()
	if r == nil || r.unsaved {
		return
	}
	switch arrived, failed := s.rustic.uploads.arrived.Load(), s.rustic.uploads.failed.Load(); {
	case arrived != r.arrived:
		r.arrived, r.failed, r.failing = arrived, failed, time.Time{}
	case failed != r.failed:
		r.failed, r.failing = failed, now
	}
	failing := !r.failing.IsZero() && now.Sub(r.failing) < failingFor
	moved, err := s.rustic.transferred()
	if errors.Is(err, fs.ErrPermission) {
		if r.moved == "" {
			s.log.Printf("run %d: Rusticle can't tell whether it goes on: %v", r.id, err)
		}
		moved = now.String()
	}
	if moved != r.moved && !failing {
		r.moved, r.progressed = moved, now
		if r.stalled {
			s.log.Printf("run %d goes on", r.id)
			if r.stalled = false; s.stallOver("went on") {
				r.alerted = time.Time{} // so that nobody is left with this if it stalls again
			}
		}
		return
	}
	if now.Sub(r.progressed) < stalledAfter {
		return
	}
	if !r.stalled {
		s.log.Printf("run %d is stalled: it has made no progress since %s", r.id, r.progressed.Format(time.DateTime))
	}
	r.stalled = true
	if r.alerted.IsZero() || now.Sub(r.alerted) >= repeatAfter {
		r.alerted = now
		what := "It has read and sent nothing for an hour."
		if failing {
			what = "None of its uploads has arrived for an hour, although rustic keeps trying."
		}
		s.notify(alert{Event: "stalled", Plan: r.plan, Run: r.id, Title: "A backup makes no progress",
			Text: what + " Rusticle doesn't stop it, but other backups wait until it ends. " + storedSafe +
				" Check that the folders of the plan can be opened and that this NAS reaches AWS. If the backup doesn't go on, cancel it in Rusticle, so that the others can run."}, map[string]bool{})
	}
}

// addStall says since when a run is stalled. One that ended is not, although it stays active for a moment.
func (s *Service) addStall(r *run) {
	if r.Result == "running" {
		r.StalledSince = s.stalledSince(r.ID)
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
