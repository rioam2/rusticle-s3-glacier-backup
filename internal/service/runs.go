package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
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
	QueuedBehind string         `json:"queuedBehind"`
	Ended        *int64         `json:"endedAt"`
	Result       string         `json:"result"` // running, succeeded, succeededWithWarnings, failed or interrupted
	Problem      *attentionItem `json:"problem"`
	Snapshot     string         `json:"snapshot"`
	Files        int64          `json:"files"`
	Changed      int64          `json:"changed"`
	Added        int64          `json:"added"`
	Unread       int            `json:"unread"`
	Output       string         `json:"output"`
	// Only when one run is read.
	UnreadFiles []unreadFile `json:"unreadFiles,omitempty"`
}

type runningItem struct {
	ID      int64  `json:"id"`
	Plan    int64  `json:"plan"`
	Name    string `json:"name"`
	Started int64  `json:"startedAt"`
}

func (s *Service) run(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	found, err := s.db.runs("id = ?", id)
	if err != nil {
		s.fail(w, err)
		return
	}
	if len(found) == 0 {
		refuse(w, http.StatusNotFound, "there is no such run")
		return
	}
	if found[0].UnreadFiles, err = s.db.unreadFiles(id); err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, found[0])
}

// startRun puts a plan in the queue. It answers with the run if that started at once.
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
	started, refused, err := s.startNext(plan)
	switch {
	case err == errStopping:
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

var errStopping = errors.New("Rusticle is stopping")

// startNext adds plans to the queue, then starts the first one in it unless a backup is running.
// Every backup starts here, because rustic has no locks of its own. refused says why the last of the
// plans didn't join the queue, if it didn't.
func (s *Service) startNext(add ...int64) (started *startedRun, refused string, err error) {
	// Closing waits for the runs, so none may start after it began to wait.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runsContext.Err() != nil {
		return nil, "", errStopping
	}
	started, refused, err = s.db.startNext(s.now().Unix(), add)
	if started != nil {
		s.runs.Go(func() {
			s.backUp(s.runsContext, *started)
			if _, _, err := s.startNext(); err != nil && err != errStopping {
				s.log.Printf("the next backup can't start yet: %v", err) // the schedule tries again
			}
		})
	}
	return started, refused, err
}

// startedRun is what a backup needs to know. Edits to the plan don't reach it.
type startedRun struct {
	run
	label string
	first bool // no snapshot in this storage class yet, so there may be no repository
}

func (s *Service) backUp(ctx context.Context, r startedRun) {
	s.log.Printf("backup of %q started, run %d", r.Settings.Name, r.ID)
	result, err := s.makeBackup(ctx, r)
	if ctx.Err() != nil && result.snapshot == "" {
		return // the next start marks it as interrupted
	}
	if err != nil {
		s.log.Printf("run %d: %v", r.ID, err)
		result = backupResult{problem: &attentionItem{"The backup could not be made",
			"Rusticle ran into a problem of its own. " + storedSafe + " The container log says what happened. Correct it, then run the plan again."}}
	}
	r.Result = "succeeded"
	if result.snapshot == "" {
		r.Result = "failed"
	} else if result.problem != nil {
		r.Result = "succeededWithWarnings"
	}
	// Until it is saved, the run counts as running, and never as a success.
	for {
		err := s.db.endRun(r.ID, r.Result, s.now().Unix(), result)
		if err == nil {
			break
		}
		s.log.Printf("run %d %s, but this can't be saved: %v", r.ID, r.Result, err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(10 * time.Second):
		}
	}
	s.log.Printf("backup of %q ended, run %d: %s", r.Settings.Name, r.ID, r.Result)
	select {
	case s.alertDue <- struct{}{}:
	default: // it is already told
	}
}

func (s *Service) makeBackup(ctx context.Context, r startedRun) (backupResult, error) {
	for _, folder := range r.Settings.Folders {
		err := s.checkFolder(folder)
		if err == errMissing {
			return backupResult{problem: &attentionItem{"Nothing was backed up: a folder is missing",
				fmt.Sprintf("The folder %s was not found, so nothing was copied. %s Mount the folder, then run the plan again.", folder, storedSafe)}}, nil
		}
		if err != nil {
			return backupResult{problem: &attentionItem{"Nothing was backed up: a folder can't be used",
				fmt.Sprintf("%v %s Correct the folder or edit the plan, then run it again.", err, storedSafe)}}, nil
		}
	}
	c, err := s.db.connection(s.vault)
	if err != nil {
		return backupResult{}, err
	}
	if c == nil {
		return backupResult{}, errors.New(notConnected)
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	if err != nil {
		return backupResult{}, err
	}
	n := slices.IndexFunc(block.Repositories, func(repo repository) bool { return repo.Class == r.Settings.StorageClass })
	if n < 0 {
		return backupResult{}, fmt.Errorf("the settings block has no repository for %s", r.Settings.StorageClass)
	}
	password, err := s.db.repositoryPassword(s.vault)
	if err != nil {
		return backupResult{}, err
	}
	return s.rustic.backup(ctx, rusticRepository{block.Repositories[n], block.Region, c.key, password}, r.label, r.Settings, r.first)
}

// startNext adds plans to the queue. If nothing is running, it then takes the first one out and
// records a run with that plan's current settings.
func (s *store) startNext(at int64, add []int64) (started *startedRun, refused string, err error) {
	tx, err := s.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	for _, plan := range add {
		var enabled, queued, running bool
		var ahead sql.NullString
		err := tx.QueryRow(`SELECT enabled, EXISTS (SELECT * FROM queue WHERE plan = plans.id), EXISTS (SELECT * FROM runs WHERE plan = plans.id AND result = 'running'),
			(SELECT name FROM runs WHERE result = 'running') FROM plans WHERE id = ?`, plan).Scan(&enabled, &queued, &running, &ahead)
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
		case queued && ahead.Valid:
			refused = fmt.Sprintf("the plan is already queued behind the %s backup, and starts by itself", ahead.String)
		case queued:
			refused = "the plan is already queued, and starts by itself"
		default:
			if _, err := tx.Exec("INSERT INTO queue (plan, queued_at) VALUES (?, ?)", plan, at); err != nil {
				return nil, "", err
			}
		}
	}
	r := startedRun{}
	err = tx.QueryRow("SELECT plan, queued_at, label, " + runSettingsColumns + " FROM queue JOIN plans ON plans.id = plan WHERE NOT EXISTS (SELECT * FROM runs WHERE result = 'running') ORDER BY position LIMIT 1").
		Scan(append([]any{&r.Plan, &r.Queued, &r.label}, r.Settings.columns()...)...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, refused, tx.Commit()
	}
	if err != nil {
		return nil, "", err
	}
	err = tx.QueryRow("SELECT NOT EXISTS (SELECT * FROM runs WHERE snapshot IS NOT NULL AND storage_class = ?)", r.Settings.StorageClass).Scan(&r.first)
	if err != nil {
		return nil, "", err
	}
	err = tx.QueryRow("INSERT INTO runs (plan, queued_at, started_at, result, "+runSettingsColumns+") VALUES (?, ?, ?, 'running', ?, ?, ?, ?) RETURNING id",
		append([]any{r.Plan, r.Queued, at}, r.Settings.columns()...)...).Scan(&r.ID)
	if err != nil {
		return nil, "", err
	}
	if _, err := tx.Exec("DELETE FROM queue WHERE plan = ?", r.Plan); err != nil {
		return nil, "", err
	}
	if err := tx.Commit(); err != nil {
		return nil, "", err
	}
	return &r, refused, nil
}

func (s *store) endRun(id int64, result string, at int64, b backupResult) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var title, text, snapshot any
	if b.problem != nil {
		title, text = b.problem.Title, b.problem.Text
	}
	if b.snapshot != "" {
		snapshot = b.snapshot
	}
	_, err = tx.Exec("UPDATE runs SET result = ?, ended_at = ?, problem_title = ?, problem_text = ?, snapshot = ?, files = ?, changed = ?, added = ?, unread = ?, output = ?, alert_due = ? WHERE id = ?",
		result, at, title, text, snapshot, b.files, b.changed, b.added, b.unread, b.output, result != "succeeded", id)
	if err != nil {
		return err
	}
	for n, f := range b.unreadFiles {
		if _, err := tx.Exec("INSERT INTO unread_files (run, position, path, reason) VALUES (?, ?, ?, ?)", id, n, f.Path, f.Reason); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// interruptRuns marks the run that was cut off when Rusticle stopped.
func (s *store) interruptRuns() error {
	_, err := s.Exec("UPDATE runs SET result = 'interrupted', problem_title = ?, problem_text = ? WHERE result = 'running'",
		"Rusticle stopped during this backup", "The container was stopped or restarted before a new snapshot was confirmed. "+storedSafe+" Run the plan again.")
	return err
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
	rows, err := s.Query("SELECT id, plan, name, started_at FROM runs WHERE result = 'running'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	running := []runningItem{}
	for rows.Next() {
		var r runningItem
		if err := rows.Scan(&r.ID, &r.Plan, &r.Name, &r.Started); err != nil {
			return nil, err
		}
		running = append(running, r)
	}
	return running, rows.Err()
}

// runs reads the runs that match a condition.
func (s *store) runs(where string, args ...any) ([]run, error) {
	// Only a backup that ran when the plan joined the queue, with none after it, was all that it waited for.
	const behind = `coalesce((SELECT name FROM runs AS ahead WHERE ahead.id = (SELECT max(id) FROM runs AS earlier WHERE earlier.id < runs.id)
		AND ahead.started_at <= runs.queued_at AND runs.queued_at <= ahead.ended_at AND runs.queued_at < runs.started_at), '')`
	rows, err := s.Query("SELECT id, plan, queued_at, "+behind+", started_at, ended_at, result, problem_title, problem_text, coalesce(snapshot, ''), files, changed, added, unread, output, "+runSettingsColumns+" FROM runs WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []run{}
	for rows.Next() {
		var r run
		var title, text sql.NullString
		if err := rows.Scan(append([]any{&r.ID, &r.Plan, &r.Queued, &r.QueuedBehind, &r.Started, &r.Ended, &r.Result, &title, &text, &r.Snapshot,
			&r.Files, &r.Changed, &r.Added, &r.Unread, &r.Output}, r.Settings.columns()...)...); err != nil {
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
