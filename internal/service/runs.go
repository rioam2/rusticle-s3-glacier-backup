package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// run is one backup. Times are in Unix seconds.
type run struct {
	ID       int64       `json:"id"`
	Plan     int64       `json:"plan"`
	Settings runSettings `json:"settings"` // the plan's when the run started
	Queued   *int64      `json:"queuedAt"` // null for runs from before the queue
	Started  int64       `json:"startedAt"`
	// The one backup that the plan waited for. Empty if it didn't wait, or for several.
	QueuedBehind  string         `json:"queuedBehind"`
	Ended         *int64         `json:"endedAt"`
	Cancelled     *int64         `json:"cancelledAt"` // when the user cancelled it. It stays running until rustic has stopped. Null for a cancelled one that Rusticle skipped
	Result        string         `json:"result"`      // running, succeeded, succeededWithWarnings, failed, cancelled or interrupted
	Problem       *attentionItem `json:"problem"`
	Snapshot      string         `json:"snapshot"`
	Files         int64          `json:"files"`
	Changed       int64          `json:"changed"`
	Added         int64          `json:"added"`
	Unread        int            `json:"unread"`
	Output        string         `json:"output"`
	Step          *int           `json:"step"`            // how far it got if it failed or was cancelled, or null if unknown
	FoundEmpty    bool           `json:"foundEmpty"`      // it failed because a folder is empty that had files, which the user can let through
	Dropped       bool           `json:"dropped"`         // much less is in its snapshot than in the last one that passed
	DropConfirmed *int64         `json:"dropConfirmedAt"` // when the user said that this is right
	Retry         int            `json:"retry"`           // which one it is after a failed run, or 0
	RetryAt       *int64         `json:"retryAt"`         // null unless it failed and is tried again
	// When it last made progress. Null unless it is stalled.
	StalledSince *int64 `json:"stalledSince"`
	// Only when one run is read.
	UnreadFiles []unreadFile       `json:"unreadFiles,omitempty"`
	Containers  []stoppedContainer `json:"containers,omitempty"` // in the order that they stop
}

type runningItem struct {
	ID      int64  `json:"id"`
	Plan    int64  `json:"plan"`
	Name    string `json:"name"`
	Started int64  `json:"startedAt"`
	Stalled bool   `json:"stalled"`
	// The user cancelled it, and rustic has not stopped yet.
	Cancelled bool        `json:"cancelled"`
	Progress  progressNow `json:"progress"`
}

func (s *Service) run(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	found, err := s.db.runs("id = ?", id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(found) == 0 {
		refuse(w, http.StatusNotFound, noRun)
		return
	}
	if found[0].UnreadFiles, err = s.db.unreadFiles(id); err != nil {
		s.fail(w, err)
		return
	}
	if found[0].Containers, err = s.db.stoppedContainers(id); err != nil {
		s.fail(w, err)
		return
	}
	s.addStall(&found[0])
	writeJSON(w, http.StatusOK, found[0])
}

// startRun puts a plan in the queue, with allowEmpty=true to let empty folders through for this run. It answers
// with the run if that started at once.
func (s *Service) startRun(w http.ResponseWriter, r *http.Request) {
	confirmed, err := s.db.kitConfirmed()
	if err != nil {
		s.fail(w, err)
		return
	}
	if !confirmed {
		refuse(w, http.StatusConflict, kitFirst)
		return
	}
	plan, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	started, refused, err := s.startNext(r.URL.Query().Get("allowEmpty") == "true", joining{plan: plan})
	switch {
	case err == errStopping, err == errStarting:
		refuse(w, http.StatusServiceUnavailable, err.Error())
	case err != nil:
		s.fail(w, err)
	case started != nil && started.Plan == plan:
		writeJSON(w, http.StatusCreated, map[string]int64{"id": started.ID})
	case refused == noPlan:
		refuse(w, http.StatusNotFound, refused)
	case refused != "":
		refuse(w, http.StatusConflict, refused)
	default:
		writeJSON(w, http.StatusAccepted, struct{}{})
	}
}

// cancelRun stops the running backup. It is saved first, so that a restart doesn't run the plan again.
func (s *Service) cancelRun(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	refused, err := s.db.cancelRun(id, s.now().Unix())
	switch {
	case err != nil:
		s.fail(w, err)
	case refused == noRun:
		refuse(w, http.StatusNotFound, refused)
	case refused != "":
		refuse(w, http.StatusConflict, refused)
	default:
		s.mu.Lock() // a run that starts is saved before it is active
		s.watch.Lock()
		if s.active != nil && s.active.id == id && s.active.uploading.Err() == nil {
			s.rustic.progress.say("You cancelled it")
			s.active.cancel()
		}
		s.watch.Unlock()
		s.mu.Unlock()
		writeJSON(w, http.StatusAccepted, struct{}{})
	}
}

// leaveQueue cancels a backup that waits for its turn, and answers with the run that records it.
func (s *Service) leaveQueue(w http.ResponseWriter, r *http.Request) {
	plan, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	id, err := s.db.leaveQueue(plan, s.now().Unix())
	switch {
	case errors.Is(err, sql.ErrNoRows):
		refuse(w, http.StatusConflict, "the plan is not queued")
	case err != nil:
		s.fail(w, err)
	default:
		s.wakeAlerts() // a failure that is not retried anymore
		writeJSON(w, http.StatusOK, map[string]int64{"id": id})
	}
}

var (
	errStopping = errors.New("Rusticle is stopping")
	errStarting = errors.New("Rusticle first starts the containers that an earlier backup stopped, which takes a few minutes. Try again after that")
)

// joining is a plan that joins the queue. due is when Rusticle wanted it to start, in Unix seconds, or nil if the
// user starts it.
type joining struct {
	plan int64
	due  *int64
}

// startNext adds plans to the queue, then starts the first one in it unless a backup is running.
// Every backup starts here, because rustic has no locks of its own. refused says why the last of the
// plans didn't join the queue, if it didn't. allowEmpty lets empty folders through in the runs of the added plans.
func (s *Service) startNext(allowEmpty bool, add ...joining) (started *startedRun, refused string, err error) {
	// Closing waits for the runs, so none may start after it began to wait.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runsContext.Err() != nil {
		return nil, "", errStopping
	}
	if !s.recovered {
		err := s.startLeft()
		if err == nil {
			err = s.db.interruptRuns(s.now().Unix())
		}
		if err != nil {
			s.noteDatabase(err)
			return nil, "", err
		}
		s.recovered = true
		s.wakeAlerts()
	}
	select {
	case <-s.released:
	default:
		return nil, "", errStarting
	}
	started, refused, err = s.db.startNext(s.now().Unix(), allowEmpty, add)
	if err != nil {
		s.noteDatabase(err)
	}
	if started != nil {
		s.noteDatabase(nil) // an old problem would start the containers of this run early
		ctx, cancel := context.WithCancel(s.runsContext)
		s.setActive(&activeRun{id: started.ID, plan: started.Settings.Name, progressed: s.now(), uploading: ctx, cancel: cancel})
		s.runs.Go(func() {
			defer cancel()
			s.backUp(ctx, *started)
			s.setActive(nil)
			s.startNext(false) // if that fails, the schedule tries again
		})
	}
	return started, refused, err
}

// startedRun is what a backup needs to know. Edits to the plan don't reach it.
type startedRun struct {
	run
	label      string
	first      bool // no snapshot in this storage class yet, so there may be no repository
	allowEmpty bool // only for this run, so neither a retry nor a scheduled run gets it
	containers list // the names of those that the plan stops
	stopHours  int  // at most
}

// backUp makes a backup. uploading ends when the user cancels it, or with the service.
func (s *Service) backUp(uploading context.Context, r startedRun) {
	ctx := s.runsContext
	s.log.Printf("backup of %q started, run %d", r.Settings.Name, r.ID)
	log := s.rustic.progress
	log.say("The backup of %s started%s", r.Settings.Name, tries(r.Retry))
	result, err := s.makeBackup(uploading, &r)
	if ctx.Err() != nil && result.snapshot == "" {
		return // the next start marks it as interrupted, or as cancelled
	}
	cancelled := uploading.Err() != nil && result.snapshot == ""
	if cancelled {
		result.problem, result.output = &attentionItem{cancelledTitle, cancelledText(result.added)}, ""
	} else if err != nil {
		s.log.Printf("run %d: %v", r.ID, err)
		result = backupResult{problem: &attentionItem{"The backup could not be made",
			"Rusticle ran into a problem of its own. " + storedSafe + " The container log says what happened. Correct it, then run the plan again."}}
	}
	r.Result = "succeeded"
	if cancelled {
		r.Result = "cancelled"
	} else if result.snapshot == "" {
		r.Result = "failed"
	} else if result.problem != nil {
		r.Result = "succeededWithWarnings"
	}
	switch {
	case cancelled:
		log.say("The backup was cancelled")
	case r.Result == "failed":
		log.say("ERROR %s", result.problem.Title)
	default:
		log.say("The backup made the snapshot %s", result.snapshot)
	}
	// Until it is saved, the run counts as running, and never as a success.
	for {
		now := s.now()
		var retryAt *int64
		if r.Result == "failed" && !result.final && r.Retry < len(retryDelays) {
			retryAt = new(now.Add(retryDelays[r.Retry]).Unix())
		}
		saved, err := s.db.endRun(r.run, now.Unix(), retryAt, result)
		if err == nil {
			r.Result = saved
			s.noteDatabase(nil)
			break
		}
		s.log.Printf("run %d %s, but this can't be saved: %v", r.ID, r.Result, err)
		s.watch.Lock()
		s.active.unsaved, s.active.stalled = true, false
		s.watch.Unlock()
		s.noteDatabase(err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(savePause):
		}
	}
	s.log.Printf("backup of %q ended, run %d: %s", r.Settings.Name, r.ID, r.Result)
	s.wakeAlerts()
	s.forgetOldRuns()
}

func tries(retry int) string {
	if retry == 0 {
		return ""
	}
	return fmt.Sprintf(" as retry %d of %d", retry, len(retryDelays))
}

const cancelledTitle = "You cancelled this backup"

// cancelledText says what became of what a cancelled backup uploaded. rustic saves its index every 5 minutes,
// and uses again only what is in there.
func cancelledText(uploaded int64) string {
	kept := "What it uploaded before that stays on AWS,"
	if uploaded > 0 {
		kept = fmt.Sprintf("It uploaded %.1f GB before that, which stays on AWS,", float64(uploaded)/1e9)
	}
	return "No new snapshot was confirmed. " + storedSafe + " " + kept + " and the next backup uses it, except for up to about the last 5 minutes. " +
		"Rusticle doesn't try this backup again before the plan's next time."
}

func (s *Service) makeBackup(uploading context.Context, r *startedRun) (backupResult, error) {
	empty, problem, err := s.checkFolders(uploading, r.Settings.Folders)
	if err != nil || problem != nil {
		return backupResult{final: true, problem: problem}, err
	}
	if len(empty) > 0 && r.allowEmpty {
		s.rustic.progress.say("WARN Empty folders were let through for this run: %s", strings.Join(empty, ", "))
	} else if len(empty) > 0 {
		if emptied, err := s.checkEmptied(uploading, r.Plan, empty); err != nil {
			return backupResult{}, err
		} else if emptied != nil {
			return *emptied, nil
		}
	}
	repo, err := s.repository(r.Settings.StorageClass)
	if err != nil {
		return backupResult{}, err
	}
	if repo.limit > 0 {
		s.rustic.progress.say("It uploads at most %d Mbit/s", repo.limit)
	}
	start := func(early string) {}
	early := "" // why containers had to start again before rustic had read everything
	if len(r.containers) > 0 {
		d, problem, err := s.planStops(uploading, r)
		if err != nil || problem != nil {
			return backupResult{problem: problem}, err
		}
		stoppedAt := s.now()
		var once sync.Once // a second call waits for the first
		start = func(why string) {
			once.Do(func() {
				if early = why; why != "" {
					s.rustic.progress.say("WARN The containers start again while the backup goes on. %s", why)
				}
				s.startAgain(d, r.run)
			})
		}
		defer start("")
		if problem, err := s.stopContainers(uploading, d, r.Containers); err != nil || problem != nil {
			return backupResult{problem: problem}, err
		}
		if slices.ContainsFunc(r.Containers, func(c stoppedContainer) bool { return c.stopped }) {
			// Not uploading, because a cancelled rustic may hang in a read for long.
			watching, stop := context.WithCancel(s.runsContext)
			defer stop()
			go s.limitStops(watching, stoppedAt, r.stopHours, start)
		}
	}
	result, err := s.rustic.backup(s.runsContext, uploading, repo, r.label, r.Settings, r.first, func() { start("") })
	start("") // in case rustic never ran. It also waits for one that is under way
	if early != "" && result.snapshot != "" {
		result.noteEarlyStart(early)
	}
	return result, err
}

// repository is the one for a storage class, with what opens it.
func (s *Service) repository(class string) (rusticRepository, error) {
	c, err := s.db.connection(s.vault)
	if err != nil {
		return rusticRepository{}, err
	}
	if c == nil {
		return rusticRepository{}, errors.New(notConnected)
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	if err != nil {
		return rusticRepository{}, err
	}
	n := slices.IndexFunc(block.Repositories, func(repo repository) bool { return repo.Class == class })
	if n < 0 {
		return rusticRepository{}, fmt.Errorf("the settings block has no repository for %s", class)
	}
	password, err := s.db.repositoryPassword(s.vault)
	if err != nil {
		return rusticRepository{}, err
	}
	limit, err := s.db.uploadLimit()
	return rusticRepository{block.Repositories[n], block.Region, c.key, password, limit}, err
}

// startNext adds plans to the queue, and skips those that waited too long. If nothing is running, it then takes the first one out and
// records a run with that plan's current settings.
func (s *store) startNext(at int64, allowEmpty bool, add []joining) (started *startedRun, refused string, err error) {
	tx, err := s.begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	for _, j := range add {
		var enabled, queued, running, skips bool
		var ahead sql.NullString
		err := tx.QueryRow(`SELECT enabled, EXISTS (SELECT * FROM queue WHERE plan = plans.id), EXISTS (SELECT * FROM runs WHERE plan = plans.id AND result = 'running'),
			`+skipsLate+` AND EXISTS (SELECT * FROM queue WHERE plan = plans.id AND due_at IS NOT NULL), (SELECT name FROM runs WHERE result = 'running') FROM plans WHERE id = ?`, j.plan).
			Scan(&enabled, &queued, &running, &skips, &ahead)
		refused = ""
		switch {
		case errors.Is(err, sql.ErrNoRows):
			refused = noPlan
		case err != nil:
			return nil, "", err
		case running:
			refused = "a backup of this plan is already running"
		case !enabled:
			refused = "the plan is disabled, so enable it first"
		case queued && skips && j.due == nil: // from now on, it waits as long as it takes
			if _, err := tx.Exec("UPDATE queue SET due_at = NULL, allow_empty = ? WHERE plan = ?", allowEmpty, j.plan); err != nil {
				return nil, "", err
			}
		case queued && ahead.Valid:
			refused = fmt.Sprintf("the plan is already queued behind the %s backup, and starts by itself", ahead.String)
		case queued:
			refused = "the plan is already queued, and starts by itself"
		default:
			if _, err := tx.Exec("INSERT INTO queue (plan, queued_at, due_at, allow_empty) VALUES (?, ?, ?, ?)", j.plan, at, j.due, allowEmpty); err != nil {
				return nil, "", err
			}
		}
	}
	err = skip(tx, at, "another backup was still running", fmt.Sprintf("It could not start within %.0f minutes of its time, and it stops containers.", onTime.Minutes()), skipsLate)
	if err != nil {
		return nil, "", err
	}
	started, err = takeFromQueue(tx, at, "running", "NOT EXISTS (SELECT * FROM runs WHERE result = 'running') ORDER BY position LIMIT 1")
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refused, tx.Commit()
	}
	if err != nil {
		return nil, "", err
	}
	err = tx.QueryRow("SELECT NOT EXISTS (SELECT * FROM runs WHERE snapshot IS NOT NULL AND storage_class = ?)", started.Settings.StorageClass).Scan(&started.first)
	if err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return started, refused, nil
}

// skip takes plans that match a condition and waited too long out of the queue. Each gets a run that says why.
func skip(tx *sql.Tx, at int64, why, text, where string) error {
	for {
		r, err := takeFromQueue(tx, at, "cancelled", "due_at <= ? AND "+where+" ORDER BY position LIMIT 1", at-int64(onTime/time.Second))
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE runs SET cancelled_at = NULL, problem_title = ?, problem_text = ? WHERE id = ?", "Skipped, because "+why,
			text+" No container was stopped, and nothing was uploaded. "+storedSafe+" The plan waits for its next time, or you can run it now.", r.ID)
		if err != nil {
			return err
		}
	}
}

// takeFromQueue takes the plan that matches a condition out of the queue, and records its run.
func takeFromQueue(tx *sql.Tx, at int64, result, where string, args ...any) (*startedRun, error) {
	r := &startedRun{}
	err := tx.QueryRow("SELECT plan, queued_at, label, allow_empty, "+planContainers+", stop_hours, "+runSettingsColumns+" FROM queue JOIN plans ON plans.id = plan WHERE "+where, args...).
		Scan(append([]any{&r.Plan, &r.Queued, &r.label, &r.allowEmpty, &r.containers, &r.stopHours}, r.Settings.columns()...)...)
	if err != nil {
		return nil, err
	}
	// Whatever starts the plan while a retry waits is that retry, and a try that was cut off is made again. If such
	// runs started a new count, a plan that always fails might never send an alert.
	err = tx.QueryRow("SELECT CASE WHEN retry_at IS NOT NULL THEN retry + 1 WHEN result = 'interrupted' THEN retry ELSE 0 END FROM runs WHERE plan = ? ORDER BY id DESC LIMIT 1", r.Plan).Scan(&r.Retry)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if _, err := tx.Exec("UPDATE runs SET retry_at = NULL WHERE plan = ? AND retry_at IS NOT NULL", r.Plan); err != nil {
		return nil, err
	}
	cancelledAt := sql.NullInt64{Int64: at, Valid: result == "cancelled"} // then it ended without a start
	err = tx.QueryRow("INSERT INTO runs (plan, queued_at, started_at, cancelled_at, ended_at, result, retry, "+runSettingsColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id",
		append([]any{r.Plan, r.Queued, at, cancelledAt, cancelledAt, result, r.Retry}, r.Settings.columns()...)...).Scan(&r.ID)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec("DELETE FROM queue WHERE plan = ?", r.Plan)
	return r, err
}

const noRun = "there is no such run"

// cancelRun saves that the user cancelled a run, before anything stops it. Cancelling it again changes nothing.
func (s *store) cancelRun(id, at int64) (refused string, err error) {
	tx, err := s.begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var running bool
	err = tx.QueryRow("SELECT result = 'running' FROM runs WHERE id = ?", id).Scan(&running)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return noRun, nil
	case err != nil:
		return "", err
	case !running:
		return "the run has already ended", nil
	}
	if _, err := tx.Exec("UPDATE runs SET cancelled_at = ? WHERE id = ? AND cancelled_at IS NULL", at, id); err != nil {
		return "", err
	}
	return "", tx.Commit()
}

// leaveQueue records a run that was cancelled before it started. Without one, the next start of Rusticle would
// make up for it.
func (s *store) leaveQueue(plan, at int64) (run int64, err error) {
	tx, err := s.begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	r, err := takeFromQueue(tx, at, "cancelled", "plan = ?", plan)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec("UPDATE runs SET problem_title = ?, problem_text = ? WHERE id = ?", "You cancelled this backup before it started",
		"It was still waiting for its turn, so it uploaded nothing. "+storedSafe+" Rusticle doesn't try this backup again before the plan's next time.", r.ID)
	if err != nil {
		return 0, err
	}
	if err := failureIsFinal(tx, r.ID); err != nil {
		return 0, err
	}
	return r.ID, tx.Commit()
}

// failureIsFinal makes the alert due about the failure that a cancelled retry was for, because no retry remains.
func failureIsFinal(tx *sql.Tx, cancelled int64) error {
	_, err := tx.Exec(`UPDATE runs SET alert_due = 1 WHERE id = (SELECT max(failed.id) FROM runs AS failed JOIN runs AS cancelled ON cancelled.id = ?
		WHERE cancelled.retry > 0 AND failed.plan = cancelled.plan AND failed.id < cancelled.id AND failed.result = 'failed')`, cancelled)
	return err
}

// endRun saves how a run ended, with a warning if its snapshot has a large drop in files, and returns the result.
// An alert is due unless it succeeded or is tried again at retryAt, which a plan that was disabled meanwhile or stops
// containers and a run that was cancelled are not.
func (s *store) endRun(r run, at int64, retryAt *int64, b backupResult) (result string, err error) {
	tx, err := s.begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if b.snapshot != "" {
		if err := checkDrop(tx, &r, &b); err != nil {
			return "", err
		}
	}
	var title, text, snapshot, size, step any
	if r.Result == "failed" || r.Result == "cancelled" {
		step = b.step
	}
	if b.problem != nil {
		title, text = b.problem.Title, b.problem.Text
	}
	if b.snapshot != "" {
		snapshot, size = b.snapshot, b.size
	}
	var again bool // the user may have cancelled it just after it failed
	if err := tx.QueryRow("SELECT enabled AND cancelled_at IS NULL AND NOT "+stopsContainers+" FROM plans JOIN runs ON plans.id = plan WHERE runs.id = ?", r.ID).Scan(&again); err != nil {
		return "", err
	}
	if !again {
		retryAt = nil
	}
	_, err = tx.Exec("UPDATE runs SET result = ?, ended_at = ?, problem_title = ?, problem_text = ?, snapshot = ?, files = ?, size = ?, dropped = ?, changed = ?, added = ?, unread = ?, output = ?, step = ?, found_empty = ?, started_early = ?, retry_at = ?, alert_due = ? WHERE id = ?",
		r.Result, at, title, text, snapshot, b.files, size, r.Dropped, b.changed, b.added, b.unread, b.output, step, b.foundEmpty, b.startedEarly, retryAt, r.Result != "succeeded" && r.Result != "cancelled" && retryAt == nil, r.ID)
	if err != nil {
		return "", err
	}
	if r.Result == "cancelled" {
		if err := failureIsFinal(tx, r.ID); err != nil {
			return "", err
		}
	}
	for n, f := range b.unreadFiles {
		if _, err := tx.Exec("INSERT INTO unread_files (run, position, path, reason) VALUES (?, ?, ?, ?)", r.ID, n, f.Path, f.Reason); err != nil {
			return "", err
		}
	}
	return r.Result, tx.Commit()
}

// interruptRuns marks the run that was cut off when Rusticle stopped, and queues its plan again. That goes
// to the end of the queue, so a backup that always stops Rusticle doesn't hold up the other plans. A run that
// the user had cancelled by then stays cancelled, and its plan is not queued. Plans that stop containers are not
// queued either, and those that waited are skipped unless the user started them or it is still their time.
func (s *store) interruptRuns(at int64) error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var cancelled int64
	err = tx.QueryRow("UPDATE runs SET result = 'cancelled', ended_at = ?, problem_title = ?, problem_text = ? WHERE result = 'running' AND cancelled_at IS NOT NULL RETURNING id",
		at, cancelledTitle, cancelledText(0)).Scan(&cancelled)
	if err == nil {
		err = failureIsFinal(tx, cancelled)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err := tx.Exec("INSERT INTO queue (plan, queued_at, due_at) SELECT plans.id, ?, ? FROM runs JOIN plans ON plans.id = plan WHERE result = 'running' AND enabled AND NOT "+stopsContainers+" ON CONFLICT DO NOTHING", at, at); err != nil {
		return err
	}
	if err := skip(tx, at, "Rusticle was stopped while it waited", "Backups that stop containers are not made up for.", stopsContainers); err != nil {
		return err
	}
	const stopped = "The container was stopped or restarted before a new snapshot was confirmed. " + storedSafe
	_, err = tx.Exec("UPDATE runs SET result = 'interrupted', problem_title = ?, problem_text = (SELECT CASE WHEN NOT enabled THEN ? WHEN "+stopsContainers+" THEN ? ELSE ? END FROM plans WHERE id = plan), alert_due = 1 WHERE result = 'running'",
		"Rusticle stopped during this backup", stopped+" The plan is disabled, so it was not queued again.", stopped+" The plan stops containers, so it waits for its next time.",
		stopped+" Rusticle queued the plan again. There is nothing to do unless that backup fails too.")
	if err != nil {
		return err
	}
	return tx.Commit()
}

// runState is for live updates. A page that sees any part change reads its runs again. queued has
// the plans that wait, first to last.
func (s *store) runState() (running []runningItem, queued []int64, lastEnded int64, err error) {
	if running, err = s.running(); err != nil {
		return nil, nil, 0, err
	}
	rows, err := s.Query("SELECT plan FROM queue ORDER BY position")
	if err != nil {
		return nil, nil, 0, err
	}
	defer rows.Close()
	queued = []int64{}
	for rows.Next() {
		var plan int64
		if err := rows.Scan(&plan); err != nil {
			return nil, nil, 0, err
		}
		queued = append(queued, plan)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, 0, err
	}
	err = s.QueryRow("SELECT coalesce(max(id), 0) FROM runs WHERE result <> 'running'").Scan(&lastEnded)
	return running, queued, lastEnded, err
}

func (s *store) running() ([]runningItem, error) {
	rows, err := s.Query("SELECT id, plan, name, started_at, cancelled_at IS NOT NULL FROM runs WHERE result = 'running'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := []runningItem{}
	for rows.Next() {
		var r runningItem
		if err := rows.Scan(&r.ID, &r.Plan, &r.Name, &r.Started, &r.Cancelled); err != nil {
			return nil, err
		}
		running = append(running, r)
	}
	return running, rows.Err()
}

// runs reads the runs that match a condition.
func (s *store) runs(where string, args ...any) ([]run, error) {
	// Only a backup that ran when the plan joined the queue, with none after it, was all that it waited for. One that
	// was cancelled or skipped in the queue held up nobody.
	const behind = `coalesce((SELECT name FROM runs AS ahead WHERE ahead.id = (SELECT max(id) FROM runs AS earlier WHERE earlier.id < runs.id AND (earlier.result <> 'cancelled' OR earlier.ended_at > earlier.started_at))
		AND ahead.started_at <= runs.queued_at AND (ahead.result = 'running' OR runs.queued_at <= ahead.ended_at) AND runs.queued_at < runs.started_at), '')`
	rows, err := s.Query("SELECT id, plan, queued_at, "+behind+", started_at, ended_at, cancelled_at, result, problem_title, problem_text, coalesce(snapshot, ''), files, changed, added, unread, output, step, found_empty, dropped, drop_confirmed_at, retry, retry_at, "+runSettingsColumns+" FROM runs WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []run{}
	for rows.Next() {
		var r run
		var title, text sql.NullString
		if err := rows.Scan(append([]any{&r.ID, &r.Plan, &r.Queued, &r.QueuedBehind, &r.Started, &r.Ended, &r.Cancelled, &r.Result, &title, &text, &r.Snapshot,
			&r.Files, &r.Changed, &r.Added, &r.Unread, &r.Output, &r.Step, &r.FoundEmpty, &r.Dropped, &r.DropConfirmed, &r.Retry, &r.RetryAt}, r.Settings.columns()...)...); err != nil {
			return nil, err
		}
		if title.Valid {
			r.Problem = &attentionItem{title.String, text.String}
		}
		runs = append(runs, r)
	}
	return runs, rows.Err()
}

func (s *store) unreadFiles(run int64) ([]unreadFile, error) {
	rows, err := s.Query("SELECT path, reason FROM unread_files WHERE run = ? ORDER BY position", run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var files []unreadFile
	for rows.Next() {
		var f unreadFile
		if err := rows.Scan(&f.Path, &f.Reason); err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	return files, rows.Err()
}
