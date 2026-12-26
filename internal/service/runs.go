package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// run is one backup. Times are in Unix seconds.
type run struct {
	ID       int64          `json:"id"`
	Plan     int64          `json:"plan"`
	Settings planSettings   `json:"settings"` // the plan's when the run started
	Started  int64          `json:"startedAt"`
	Ended    *int64         `json:"endedAt"`
	Result   string         `json:"result"` // running, succeeded, succeededWithWarnings, failed or interrupted
	Problem  *attentionItem `json:"problem"`
	Snapshot string         `json:"snapshot"`
	Files    int64          `json:"files"`
	Changed  int64          `json:"changed"`
	Added    int64          `json:"added"`
	Unread   int            `json:"unread"`
	Output   string         `json:"output"`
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

// startRun answers as soon as the run is recorded.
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
	// Closing waits for the runs, so none may start after it began to wait.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runsContext.Err() != nil {
		refuse(w, http.StatusServiceUnavailable, "Rusticle is stopping")
		return
	}
	started, blocking, err := s.db.startRun(plan, s.now().Unix())
	switch {
	case err != nil:
		s.fail(w, err)
	case blocking != "":
		refuse(w, http.StatusConflict, fmt.Sprintf("the %s backup is running, and backups run one at a time", blocking))
	case started == nil:
		refuse(w, http.StatusNotFound, noPlan)
	default:
		s.runs.Go(func() { s.backUp(s.runsContext, *started) })
		writeJSON(w, http.StatusCreated, map[string]int64{"id": started.ID})
	}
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

// startRun records a run with the plan's current settings. It returns the name of the running plan
// instead if there is one, and nothing if the plan doesn't exist.
func (s *store) startRun(plan, at int64) (started *startedRun, blocking string, err error) {
	tx, err := s.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	running, err := readRunning(tx)
	if err != nil {
		return nil, "", err
	}
	if len(running) > 0 {
		return nil, running[0].Name, nil
	}
	var settings []byte
	r := startedRun{}
	err = tx.QueryRow("SELECT label, settings FROM plans WHERE id = ?", plan).Scan(&r.label, &settings)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if err := json.Unmarshal(settings, &r.Settings); err != nil {
		return nil, "", err
	}
	err = tx.QueryRow("SELECT NOT EXISTS (SELECT * FROM runs WHERE snapshot IS NOT NULL AND settings ->> 'storageClass' = ?)", r.Settings.StorageClass).Scan(&r.first)
	if err != nil {
		return nil, "", err
	}
	err = tx.QueryRow("INSERT INTO runs (plan, settings, started_at, result) VALUES (?, ?, ?, 'running') RETURNING id", plan, string(settings), at).Scan(&r.ID)
	if err != nil {
		return nil, "", err
	}
	return &r, "", tx.Commit()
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
	_, err = tx.Exec("UPDATE runs SET result = ?, ended_at = ?, problem_title = ?, problem_text = ?, snapshot = ?, files = ?, changed = ?, added = ?, unread = ?, output = ? WHERE id = ?",
		result, at, title, text, snapshot, b.files, b.changed, b.added, b.unread, b.output, id)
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

// runState is for live updates. A page that sees either part change reads its runs again.
func (s *store) runState() (running []runningItem, lastEnded int64, err error) {
	if running, err = readRunning(s); err != nil {
		return nil, 0, err
	}
	err = s.QueryRow("SELECT coalesce(max(id), 0) FROM runs WHERE result <> 'running'").Scan(&lastEnded)
	return running, lastEnded, err
}

func readRunning(q querier) ([]runningItem, error) {
	rows, err := q.Query("SELECT id, plan, settings ->> 'name', started_at FROM runs WHERE result = 'running'")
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
	rows, err := s.Query("SELECT id, plan, settings, started_at, ended_at, result, problem_title, problem_text, coalesce(snapshot, ''), files, changed, added, unread, output FROM runs WHERE "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	runs := []run{}
	for rows.Next() {
		var r run
		var settings []byte
		var title, text sql.NullString
		if err := rows.Scan(&r.ID, &r.Plan, &settings, &r.Started, &r.Ended, &r.Result, &title, &text, &r.Snapshot, &r.Files, &r.Changed, &r.Added, &r.Unread, &r.Output); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(settings, &r.Settings); err != nil {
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
