package service

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// planSettings is what the user chooses. A run keeps a copy of the ones it started with.
type planSettings struct {
	Name         string   `json:"name"`
	Folders      []string `json:"folders"`
	Exclusions   []string `json:"exclusions"` // gitignore patterns, as typed
	StorageClass string   `json:"storageClass"`
}

type plan struct {
	ID int64 `json:"id"`
	planSettings
	LastSnapshotAt *int64 `json:"lastSnapshotAt"` // Unix seconds, NULL without a snapshot
	Runs           []run  `json:"runs"`           // the latest ones, newest first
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

// checkPlan tidies the settings and checks what doesn't depend on other plans. old is the plan before an edit.
func (s *Service) checkPlan(p *planSettings, old *plan, classes []string) refusal {
	refused := refusal{Errors: map[string]string{}}
	p.Name = strings.TrimSpace(p.Name)
	switch {
	case p.Name == "":
		refused.Errors["name"] = "Enter a plan name."
	case utf8.RuneCountInString(p.Name) > 100 || strings.ContainsFunc(p.Name, func(r rune) bool { return !unicode.IsPrint(r) }):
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
	patterns := []string{}
	for n, line := range p.Exclusions {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if problem := s.patternProblem(line); problem != "" && refused.Errors["exclusions"] == "" {
			refused.Errors["exclusions"] = fmt.Sprintf("Line %d is not a valid pattern: %s. %s", n+1, line, problem)
		}
		patterns = append(patterns, line)
	}
	p.Exclusions = patterns
	if !slices.Contains(classes, p.StorageClass) {
		refused.Errors["storageClass"] = "Choose a storage class."
	}
	return refused
}

// patternProblem also refuses patterns that rustic accepts but that don't do what they seem to.
func (s *Service) patternProblem(pattern string) string {
	if strings.HasPrefix(pattern, "!") {
		return "Leave out the !. Every pattern here excludes files."
	}
	if strings.Contains(strings.TrimSuffix(pattern, "/"), "/") && !strings.HasPrefix(pattern, "**/") && !strings.HasPrefix(pattern, s.sourceDir+"/") {
		return fmt.Sprintf("It would match nothing. Write **/%s to match it in every folder, or a full path that starts with %s/.", strings.TrimPrefix(pattern, "/"), s.sourceDir)
	}
	return globProblem(pattern)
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
	var in planSettings
	if !readJSONUpTo(w, r, &in, maxPlanSize) {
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
	refused := s.checkPlan(&in, old, classes)
	if len(refused.Errors) == 0 && refused.Missing == "" {
		saved, field, problem, err := s.db.savePlan(id, in)
		if err != nil {
			s.fail(w, err)
			return
		}
		if problem == "" {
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
	rows, err := q.Query("SELECT id, settings, (SELECT max(ended_at) FROM runs WHERE plan = plans.id AND snapshot IS NOT NULL) FROM plans ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := []plan{}
	for rows.Next() {
		var p plan
		var settings []byte
		if err := rows.Scan(&p.ID, &settings, &p.LastSnapshotAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(settings, &p.planSettings); err != nil {
			return nil, err
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

// savePlan checks the settings against every other plan and saves them, as one step. It names
// the field with a problem instead if they don't go together.
func (s *store) savePlan(id int64, settings planSettings) (saved int64, field, problem string, err error) {
	tx, err := s.Begin()
	if err != nil {
		return 0, "", "", err
	}
	defer tx.Rollback()
	plans, err := readPlans(tx)
	if err != nil {
		return 0, "", "", err
	}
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
	data, err := json.Marshal(settings)
	if err != nil {
		return 0, "", "", err
	}
	if id == 0 {
		// Random, so that a plan never picks up the snapshots of an earlier install.
		err = tx.QueryRow("INSERT INTO plans (label, settings) VALUES (?, ?) RETURNING id", "plan-"+rand.Text(), string(data)).Scan(&saved)
	} else {
		_, err = tx.Exec("UPDATE plans SET settings = ? WHERE id = ?", string(data), id)
	}
	if err != nil {
		return 0, "", "", err
	}
	return saved, "", "", tx.Commit()
}
