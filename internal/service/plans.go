package service

import (
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// runSettings is what a run keeps a copy of when it starts.
type runSettings struct {
	Name         string `json:"name"`
	Folders      list   `json:"folders"`
	Exclusions   list   `json:"exclusions"` // gitignore patterns, as typed
	StorageClass string `json:"storageClass"`
}

// runSettingsColumns are in the order of runSettings.columns, for plans and for runs.
const runSettingsColumns = "name, folders, exclusions, storage_class"

func (p *runSettings) columns() []any {
	return []any{&p.Name, &p.Folders, &p.Exclusions, &p.StorageClass}
}

// planSettings is everything the user chooses for a plan.
type planSettings struct {
	runSettings
	Schedule   schedule `json:"schedule"`
	Enabled    bool     `json:"enabled"`
	Containers list     `json:"containers"` // the names of those that stop during its backups
	RunLate    bool     `json:"runLate"`    // whether it starts late if another backup runs at its time. Without containers, it always does
	StopHours  int      `json:"stopHours"`  // how long the containers may stay stopped
}

// planContainers reads plan_containers for the plan of a query.
const planContainers = "(SELECT json_group_array(name ORDER BY name) FROM plan_containers WHERE plan = plans.id)"

// stopsContainers says whether the plan of a query does. Its backups run only at its times, and are never retried.
const stopsContainers = "EXISTS (SELECT * FROM plan_containers WHERE plan = plans.id)"

// skipsLate says whether the plan of a query doesn't start late.
const skipsLate = "(" + stopsContainers + " AND NOT run_late)"

const planSettingsColumns = runSettingsColumns + ", schedule_day, schedule_time, enabled, run_late, stop_hours"

func (p *planSettings) columns() []any {
	return append(p.runSettings.columns(), &p.Schedule.Day, &p.Schedule.Time, &p.Enabled, &p.RunLate, &p.StopHours)
}

// changed applies a request to the settings of a plan, or to the defaults without one. What the
// request leaves out keeps its value.
func changed(old *plan, request json.RawMessage) (planSettings, error) {
	p := planSettings{Schedule: nightly, Enabled: true, Containers: list{}, StopHours: defaultStopHours}
	if old != nil {
		p = old.planSettings
		p.Folders, p.Exclusions, p.Containers = slices.Clone(p.Folders), slices.Clone(p.Exclusions), slices.Clone(p.Containers) // reading JSON writes into them
		if p.Schedule.Day != nil {
			p.Schedule.Day = new(*p.Schedule.Day)
		}
	}
	return p, json.Unmarshal(request, &p)
}

func (p *planSettings) tidy() {
	p.Name = strings.TrimSpace(p.Name)
	patterns := list{}
	for _, line := range p.Exclusions {
		if line = strings.TrimSpace(line); line != "" {
			patterns = append(patterns, line)
		}
	}
	p.Exclusions = patterns
	slices.Sort(p.Containers)
	p.Containers = slices.Compact(p.Containers)
}

// list is stored as a JSON array.
type list []string

func (l list) Value() (driver.Value, error) {
	data, err := json.Marshal([]string(l))
	return string(data), err
}

func (l *list) Scan(value any) error {
	text, ok := value.(string)
	if !ok {
		return fmt.Errorf("a list is stored as %T", value)
	}
	return json.Unmarshal([]byte(text), (*[]string)(l))
}

type plan struct {
	ID int64 `json:"id"`
	planSettings
	LastSnapshotAt *int64     `json:"lastSnapshotAt"` // Unix seconds, NULL without a snapshot that passed (see missing.go)
	LastBackupAt   *int64     `json:"lastBackupAt"`   // the same, but also counts one with a large drop in files. This decides whether the plan is late
	NextRunAt      *time.Time `json:"nextRunAt"`      // in the container's time zone, NULL if disabled
	QueuedAt       *int64     `json:"queuedAt"`       // Unix seconds, NULL unless it waits for its turn
	SkipsAt        *int64     `json:"skipsAt"`        // Unix seconds, when it gives up waiting. NULL unless it does
	Drop           *int64     `json:"drop"`           // the run whose large drop in files nobody confirmed, or NULL. Until then, retention must not run
	Runs           []run      `json:"runs"`           // the latest ones, newest first
	Health         string     `json:"health"`         // see plan.health
	seen           int64      // Unix seconds. The plan missed none of its times before that
	retryAt        *int64     // Unix seconds, NULL unless its last run failed and is tried again
	scheduled      int64      // Unix seconds. Its schedule names no backups before that
	running        bool
	lastResult     string // of the last run that ended and was not cancelled, or empty
}

// maxPlanSize limits what the form sends: long lists of folders and patterns.
const maxPlanSize = 64 << 10

const ownFolder = "%s holds Rusticle's own settings and cache, which are never backed up. The recovery kit replaces them."

func (s *Service) plans(w http.ResponseWriter, r *http.Request) {
	plans, err := s.db.plans()
	if err != nil {
		s.fail(w, err)
		return
	}
	for n := range plans {
		if plans[n].Runs, err = s.db.runs("plan = ? ORDER BY id DESC LIMIT 10", plans[n].ID); err != nil {
			s.fail(w, err)
			return
		}
		if len(plans[n].Runs) > 0 {
			s.addStall(&plans[n].Runs[0])
		}
		plans[n].Health = plans[n].health(s.now(), len(plans[n].Runs) > 0 && plans[n].Runs[0].StalledSince != nil)
		if plans[n].Enabled {
			plans[n].NextRunAt = new(plans[n].Schedule.next(s.now()))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plans": plans})
}

type sourceFolder struct {
	Path   string `json:"path"`
	Plan   int64  `json:"plan"`   // the one it belongs to, or 0
	Reason string `json:"reason"` // why it can't be chosen
}

// sources lists what the user mounted, and the storage classes that Terraform prepared.
func (s *Service) sources(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.sourceDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.fail(w, err)
		return
	}
	plans, err := s.db.plans()
	if err != nil {
		s.fail(w, err)
		return
	}
	classes, err := s.storageClasses()
	if err != nil {
		s.fail(w, err)
		return
	}
	folders := []sourceFolder{}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		f := sourceFolder{Path: filepath.Join(s.sourceDir, entry.Name())}
		if p := planWith(plans, f.Path, 0); p != nil {
			f.Plan, f.Reason = p.ID, fmt.Sprintf("Already in plan %s. A folder belongs to one plan.", p.Name)
		} else if s.isOwn(f.Path) {
			f.Reason = "Holds Rusticle's own settings and cache."
		}
		folders = append(folders, f)
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders, "classes": classes})
}

// sourceSize adds up the files in some folders. It is what a first backup uploads at most, because
// exclusions and compression make it less. It stops when the page no longer waits for it. Only one
// runs at a time, because it reads every folder.
func (s *Service) sourceSize(w http.ResponseWriter, r *http.Request) {
	select {
	case s.scanning <- struct{}{}:
		defer func() { <-s.scanning }()
	case <-r.Context().Done():
		return
	}
	var bytes int64
	for _, folder := range r.URL.Query()["folder"] {
		if err := s.checkFolder(folder); err != nil {
			refuse(w, http.StatusBadRequest, folder+" can't be measured")
			return
		}
		filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
			if r.Context().Err() != nil {
				return fs.SkipAll
			}
			if err != nil {
				return nil // it can't be backed up either
			}
			if entry.Name() == ownMarker {
				return fs.SkipDir
			}
			if entry.Type().IsRegular() {
				if info, err := entry.Info(); err == nil {
					bytes += info.Size()
				}
			}
			return nil
		})
	}
	writeJSON(w, http.StatusOK, map[string]int64{"bytes": bytes})
}

func (s *Service) storageClasses() (classes []string, err error) {
	c, err := s.db.connection(s.vault)
	if err != nil || c == nil {
		return nil, err
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	for _, r := range block.Repositories {
		classes = append(classes, r.Class)
	}
	return classes, err
}

func overlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// planWith returns the plan that already backs up some of this folder, leaving out the plan being edited.
func planWith(plans []plan, folder string, except int64) *plan {
	for n, p := range plans {
		if p.ID != except && slices.ContainsFunc(p.Folders, func(f string) bool { return overlap(f, folder) }) {
			return &plans[n]
		}
	}
	return nil
}

// isOwn says whether a folder is Rusticle's config folder or inside it, wherever that is mounted.
func (s *Service) isOwn(folder string) bool {
	for ; folder != s.sourceDir && folder != "/"; folder = filepath.Dir(folder) {
		if _, err := os.Lstat(filepath.Join(folder, ownMarker)); err == nil {
			return true
		}
	}
	return false
}

var errMissing = errors.New("missing")

// checkFolder makes sure that a path is a real folder inside the sources, and not a way out of them.
func (s *Service) checkFolder(path string) error {
	if filepath.Clean(path) != path || !strings.HasPrefix(path, s.sourceDir+"/") {
		return fmt.Errorf("%s is not a folder inside %s.", path, s.sourceDir)
	}
	root, err := filepath.EvalSymlinks(s.sourceDir)
	if err != nil {
		return errMissing
	}
	real, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		return errMissing
	}
	if err != nil {
		return fmt.Errorf("%s can't be opened: %v.", path, err)
	}
	if real != root+strings.TrimPrefix(path, s.sourceDir) {
		return fmt.Errorf("%s goes through a link. Pick the folder that it leads to.", path)
	}
	if info, err := os.Stat(path); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a folder.", path)
	}
	if s.isOwn(path) {
		return fmt.Errorf(ownFolder, path)
	}
	return nil
}

// refusal names the fields of a plan that have to change. missing is a folder that is not mounted.
type refusal struct {
	Errors  map[string]string `json:"errors"`
	Missing string            `json:"missing,omitempty"`
}

// checkPlan checks what doesn't depend on other plans. old is the plan before an edit, and docker the endpoint.
func (s *Service) checkPlan(p planSettings, old *plan, classes []string, docker string) refusal {
	refused := refusal{Errors: map[string]string{}}
	name := strings.TrimSpace(p.Name)
	switch {
	case name == "":
		refused.Errors["name"] = "Enter a plan name."
	case utf8.RuneCountInString(name) > 100 || strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		refused.Errors["name"] = "Use at most 100 letters, on one line."
	}
	if len(p.Folders) == 0 {
		refused.Errors["folders"] = "Pick at least one folder. A plan with no folders has nothing to back up."
	}
	for n, folder := range p.Folders {
		for _, other := range p.Folders[:n] {
			if overlap(folder, other) {
				refused.Errors["folders"] = fmt.Sprintf("%s and %s hold the same files, which would be in this plan twice. Pick only one.", other, folder)
			}
		}
		if old != nil && slices.Contains(old.Folders, folder) {
			continue // it may be missing right now, which must not block other changes
		}
		if err := s.checkFolder(folder); err == errMissing {
			refused.Missing = folder
		} else if err != nil {
			refused.Errors["folders"] = err.Error()
		}
	}
	for n, line := range p.Exclusions {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if problem := patternProblem(line, s.sourceDir); problem != "" && refused.Errors["exclusions"] == "" {
			refused.Errors["exclusions"] = fmt.Sprintf("Line %d is not a valid pattern: %s. %s", n+1, line, problem)
		}
	}
	if !slices.Contains(classes, p.StorageClass) {
		refused.Errors["storageClass"] = "Choose a storage class."
	}
	for _, name := range p.Containers {
		if !containerName.MatchString(name) {
			refused.Errors["containers"] = fmt.Sprintf("%q is not the name of a container.", name)
		} else if docker == "" && (old == nil || !slices.Contains(old.Containers, name)) {
			refused.Errors["containers"] = "Docker access is off. Add a Docker endpoint in Settings to choose containers."
		}
	}
	if p.StopHours < 1 || p.StopHours > maxStopHours {
		refused.Errors["stopHours"] = fmt.Sprintf("Enter a whole number of hours from 1 to %d.", maxStopHours)
	}
	if problem := p.Schedule.problem(); problem != "" {
		refused.Errors["schedule"] = problem
	}
	return refused
}

func (s *Service) createPlan(w http.ResponseWriter, r *http.Request) { s.savePlan(w, r, 0) }

func (s *Service) editPlan(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id <= 0 {
		refuse(w, http.StatusNotFound, noPlan)
		return
	}
	s.savePlan(w, r, id)
}

const (
	noPlan   = "there is no such plan"
	kitFirst = "save the recovery kit first"
)

// savePlan creates a plan if id is 0.
func (s *Service) savePlan(w http.ResponseWriter, r *http.Request, id int64) {
	var request json.RawMessage
	if !readJSONUpTo(w, r, &request, maxPlanSize) {
		return
	}
	confirmed, err := s.db.kitConfirmed()
	if err != nil {
		s.fail(w, err)
		return
	}
	if !confirmed {
		refuse(w, http.StatusConflict, kitFirst)
		return
	}
	classes, err := s.storageClasses()
	if err != nil {
		s.fail(w, err)
		return
	}
	docker, err := s.db.dockerEndpoint()
	if err != nil {
		s.fail(w, err)
		return
	}
	plans, err := s.db.plans()
	if err != nil {
		s.fail(w, err)
		return
	}
	var old *plan
	if id != 0 {
		n := slices.IndexFunc(plans, func(p plan) bool { return p.ID == id })
		if n < 0 {
			refuse(w, http.StatusNotFound, noPlan)
			return
		}
		old = &plans[n]
	}
	settings, err := changed(old, request)
	if err != nil {
		refuse(w, http.StatusBadRequest, "the request could not be read")
		return
	}
	// This looks at folders, which may be slow, so it comes before the transaction.
	refused := s.checkPlan(settings, old, classes, docker)
	if len(refused.Errors) == 0 && refused.Missing == "" {
		saved, field, problem, err := s.db.savePlan(id, request, s.now())
		if err != nil {
			s.fail(w, err)
			return
		}
		if problem == "" {
			s.wakeAlerts() // a plan that was disabled is not retried
			s.wakeSettings()
			if id == 0 {
				writeJSON(w, http.StatusCreated, map[string]int64{"id": saved})
			} else {
				w.WriteHeader(http.StatusNoContent)
			}
			return
		}
		refused.Errors[field] = problem
	}
	writeJSON(w, http.StatusBadRequest, refused)
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (s *store) plans() ([]plan, error) { return readPlans(s) }

func readPlans(q querier) ([]plan, error) {
	// Times that pass during a run aren't missed, so that a long first upload isn't followed by another backup.
	const seen = "max(saved_at, coalesce((SELECT coalesce(ended_at, started_at) FROM runs WHERE plan = plans.id ORDER BY id DESC LIMIT 1), 0))"
	const drop = "(SELECT iif(" + passed + ", NULL, id) FROM runs WHERE plan = plans.id AND snapshot IS NOT NULL ORDER BY id DESC LIMIT 1)"
	const lastResult = "coalesce((SELECT result FROM runs WHERE plan = plans.id AND result NOT IN ('running', 'cancelled') ORDER BY id DESC LIMIT 1), '')"
	const lastPassed = "(SELECT ended_at FROM runs WHERE plan = plans.id AND " + passed + " ORDER BY id DESC LIMIT 1)"
	const lastMade = "(SELECT ended_at FROM runs WHERE plan = plans.id AND snapshot IS NOT NULL ORDER BY id DESC LIMIT 1)"
	rows, err := q.Query("SELECT id, "+lastPassed+", "+lastMade+", (SELECT queued_at FROM queue WHERE plan = plans.id), (SELECT due_at + ? FROM queue WHERE plan = plans.id AND "+skipsLate+"), "+drop+", "+seen+
		", (SELECT retry_at FROM runs WHERE plan = plans.id AND retry_at IS NOT NULL), scheduled_at, EXISTS (SELECT * FROM runs WHERE plan = plans.id AND result = 'running'), "+lastResult+", "+planContainers+", "+planSettingsColumns+" FROM plans ORDER BY id", onTime/time.Second)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := []plan{}
	for rows.Next() {
		var p plan
		if err := rows.Scan(append([]any{&p.ID, &p.LastSnapshotAt, &p.LastBackupAt, &p.QueuedAt, &p.SkipsAt, &p.Drop, &p.seen, &p.retryAt, &p.scheduled, &p.running, &p.lastResult, &p.Containers}, p.columns()...)...); err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

// savePlan applies a request to a plan as it is now, checks the result against every other plan and
// saves it, as one step. It names the field with a problem instead if they don't go together.
func (s *store) savePlan(id int64, request json.RawMessage, now time.Time) (saved int64, field, problem string, err error) {
	tx, err := s.Begin()
	if err != nil {
		return 0, "", "", err
	}
	defer tx.Rollback()
	plans, err := readPlans(tx)
	if err != nil {
		return 0, "", "", err
	}
	var old *plan
	if n := slices.IndexFunc(plans, func(p plan) bool { return p.ID == id }); n >= 0 {
		old = &plans[n]
	} else if id != 0 {
		return 0, "", "", errors.New(noPlan)
	}
	settings, err := changed(old, request)
	if err != nil {
		return 0, "", "", err
	}
	settings.tidy()
	for _, p := range plans {
		switch {
		case p.ID == id && p.StorageClass != settings.StorageClass:
			return 0, "storageClass", "The storage class of a plan can't be changed yet.", nil
		case p.ID == id:
		case strings.EqualFold(p.Name, settings.Name):
			return 0, "name", fmt.Sprintf("A plan called %s already exists. Choose a different name.", p.Name), nil
		case p.StorageClass != settings.StorageClass:
			return 0, "storageClass", fmt.Sprintf("For now, all plans use the same storage class. Yours use %s.", classNames[p.StorageClass]), nil
		}
	}
	for _, folder := range settings.Folders {
		if p := planWith(plans, folder, id); p != nil {
			return 0, "folders", fmt.Sprintf("%s, or a folder inside or around it, is already in plan %s. A folder belongs to one plan.", folder, p.Name), nil
		}
	}
	at, scheduled := now.Unix(), now.Unix()
	// A plan that is late stays so, whatever its new schedule is.
	if old != nil && (old.late(now) || old.Enabled == settings.Enabled && reflect.DeepEqual(old.Schedule, settings.Schedule)) {
		scheduled = old.scheduled
	}
	if id == 0 {
		// Random, so that a plan never picks up the snapshots of an earlier install.
		err = tx.QueryRow("INSERT INTO plans (label, saved_at, scheduled_at, "+planSettingsColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id",
			append([]any{"plan-" + rand.Text(), at, scheduled}, settings.columns()...)...).Scan(&saved)
	} else {
		_, err = tx.Exec("UPDATE plans SET ("+planSettingsColumns+", saved_at, scheduled_at) = (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) WHERE id = ?", append(settings.columns(), at, scheduled, id)...)
	}
	if err != nil {
		return 0, "", "", err
	}
	stops := max(id, saved)
	if _, err := tx.Exec("DELETE FROM plan_containers WHERE plan = ?", stops); err != nil {
		return 0, "", "", err
	}
	for _, name := range settings.Containers {
		if _, err := tx.Exec("INSERT INTO plan_containers (plan, name) VALUES (?, ?)", stops, name); err != nil {
			return 0, "", "", err
		}
	}
	if !settings.Enabled {
		if _, err := tx.Exec("DELETE FROM queue WHERE plan = ?", id); err != nil {
			return 0, "", "", err
		}
	}
	if !settings.Enabled || len(settings.Containers) > 0 {
		// Without a retry, the failure is final.
		if _, err := tx.Exec("UPDATE runs SET retry_at = NULL, alert_due = 1 WHERE plan = ? AND retry_at IS NOT NULL", id); err != nil {
			return 0, "", "", err
		}
	}
	return saved, "", "", tx.Commit()
}
