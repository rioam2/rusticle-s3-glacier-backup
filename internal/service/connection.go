package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// lastTest is kept so that pages can show the connection without calling AWS.
type lastTest struct {
	TestedAt time.Time        `json:"testedAt"`
	Problem  *attentionItem   `json:"problem"`
	Limits   map[string]limit `json:"limits"`
}

type connection struct {
	settingsBlock string // as printed by Terraform
	key           backupKey
	lastTest      lastTest
}

type checkState struct {
	Name   string `json:"name"`
	State  string `json:"state"` // passed, checking, waiting, failed or notRun
	Detail string `json:"detail,omitempty"`
}

// connection is what the settings page shows. It never holds the secret key.
func (s *Service) connection(w http.ResponseWriter, r *http.Request) {
	c, err := s.db.connection(s.vault)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		refuse(w, http.StatusNotFound, notConnected)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		SettingsBlock string `json:"settingsBlock"`
		KeyID         string `json:"keyId"`
		lastTest
	}{c.settingsBlock, c.key.ID, c.lastTest})
}

const notConnected = "Rusticle is not connected to AWS yet"

// connect tests a settings block and backup key, and saves them only if every check passes.
func (s *Service) connect(w http.ResponseWriter, r *http.Request) {
	var in struct{ SettingsBlock, KeyID, SecretKey string }
	if !readJSON(w, r, &in) {
		return
	}
	if !s.kitUnconfirmed(w) {
		return
	}
	refuseField := func(field, reason string) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"field": field, "error": reason + " Nothing was saved."})
	}
	block, plain, err := parseSettingsBlock(in.SettingsBlock)
	c := connection{settingsBlock: plain, key: backupKey{strings.TrimSpace(in.KeyID), strings.TrimSpace(in.SecretKey)}}
	switch {
	case err != nil:
		refuseField("settingsBlock", err.Error())
	case c.key.ID == "":
		refuseField("keyId", "Enter the backup key ID.")
	case c.key.Secret == "":
		refuseField("secretKey", "Enter the backup secret key.")
	default:
		t := &connectionTest{block: block, safe: "Nothing was saved and no data was changed."}
		s.test(w, r, &c, t, setupChecks, func() error {
			if c.lastTest.Problem != nil {
				return nil
			}
			return s.db.saveConnection(s.vault, c)
		})
	}
}

// retest tests the stored connection.
func (s *Service) retest(w http.ResponseWriter, r *http.Request) {
	c, err := s.db.connection(s.vault)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		refuse(w, http.StatusConflict, notConnected)
		return
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	if err != nil {
		s.fail(w, err)
		return
	}
	t := &connectionTest{block: block, safe: "Your stored backups are not affected."}
	s.test(w, r, c, t, storedChecks, func() error { return s.db.saveLastTest(c.lastTest) })
}

// test answers with a stream that repeats the state of all checks after each change. The last
// message has either a problem or passed set, or only an error if the kit was confirmed meanwhile.
// If the page goes away, nothing is saved.
func (s *Service) test(w http.ResponseWriter, r *http.Request, c *connection, t *connectionTest, checks []check, save func() error) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold updates back
	states := make([]checkState, len(checks))
	for n, check := range checks {
		states[n] = checkState{Name: check.name, State: "waiting"}
	}
	send := func(problem *attentionItem, passed bool) {
		data, _ := json.Marshal(map[string]any{"checks": states, "problem": problem, "passed": passed})
		fmt.Fprintf(w, "data: %s\n\n", data)
		http.NewResponseController(w).Flush()
	}

	t.aws = newAWS(t.block.Region, s.awsEndpoint, c.key)
	c.lastTest.Problem = nil
	for n, check := range checks {
		if n > 0 { // the first one has already passed
			states[n].State = "checking"
			send(nil, false)
		}
		ctx, cancel := context.WithTimeout(r.Context(), awsTimeout)
		f := check.run(t, ctx)
		cancel()
		if r.Context().Err() != nil {
			return
		}
		if f == nil {
			states[n].State = "passed"
			continue
		}
		if f.title == "" {
			states[n].State, states[n].Detail = "notRun", f.detail
			continue
		}
		states[n].State, states[n].Detail = "failed", f.detail
		for later := n + 1; later < len(states); later++ {
			states[later].State = "notRun"
		}
		s.log.Printf("connection test: %s: %s", check.name, f.detail)
		c.lastTest.Problem = &attentionItem{f.title, f.advice}
		break
	}
	s.updateLimits(r.Context(), c, t)
	c.lastTest.TestedAt = s.now().UTC()
	if r.Context().Err() != nil {
		return
	}
	err := save()
	if errors.Is(err, errKitConfirmed) { // too late for status 409
		data, _ := json.Marshal(map[string]string{"error": err.Error()})
		fmt.Fprintf(w, "data: %s\n\n", data)
		return
	}
	if err != nil {
		s.log.Printf("connection test: %v", err)
		send(&attentionItem{"Rusticle could not save the result", "No data on AWS was changed. The container log says why. Check that the config folder is not full, then test again."}, false)
		return
	}
	send(c.lastTest.Problem, c.lastTest.Problem == nil)
}

var limitNames = []string{"lockDays", "recoveryDays", "missedBackupHours", "massDeletion"}

// updateLimits keeps the last known value of each limit that can't be read now.
func (s *Service) updateLimits(ctx context.Context, c *connection, t *connectionTest) {
	var values map[string][]int
	if c.lastTest.Problem == nil {
		ctx, cancel := context.WithTimeout(ctx, awsTimeout)
		defer cancel()
		var err error
		if values, err = t.aws.readLimits(ctx, t.block); err != nil {
			s.log.Printf("reading the limits AWS enforces: %v", err)
		}
	}
	now, old := s.now().UTC(), c.lastTest.Limits
	c.lastTest.Limits = map[string]limit{}
	for _, name := range limitNames {
		l := old[name]
		l.Failed = values[name] == nil
		if !l.Failed {
			l.Values, l.ReadAt = values[name], &now
		}
		c.lastTest.Limits[name] = l
	}
}

const backupKeySecret = "backup-key"

// connection returns nil before setup has connected Rusticle.
func (s *store) connection(v *vault) (*connection, error) {
	var c connection
	var sealed []byte
	var testedAt int64
	var title, text sql.NullString
	err := s.QueryRow("SELECT settings_block, tested_at, problem_title, problem_text, value FROM connection JOIN secrets ON name = ?", backupKeySecret).
		Scan(&c.settingsBlock, &testedAt, &title, &text, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.lastTest.TestedAt = time.Unix(testedAt, 0).UTC()
	if title.Valid {
		c.lastTest.Problem = &attentionItem{title.String, text.String}
	}
	key, err := v.open(backupKeySecret, sealed)
	if err != nil {
		return nil, fmt.Errorf("the stored backup key: %w", err)
	}
	if err := json.Unmarshal(key, &c.key); err != nil {
		return nil, err
	}
	c.lastTest.Limits, err = s.limits()
	return &c, err
}

func (s *store) limits() (map[string]limit, error) {
	rows, err := s.Query("SELECT name, read_at, failed, value FROM limits LEFT JOIN limit_values USING (name) ORDER BY name, position")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	limits := map[string]limit{}
	for rows.Next() {
		var name string
		var readAt, value sql.NullInt64
		var failed bool
		if err := rows.Scan(&name, &readAt, &failed, &value); err != nil {
			return nil, err
		}
		l := limits[name]
		l.Failed = failed
		if readAt.Valid {
			at := time.Unix(readAt.Int64, 0).UTC()
			l.ReadAt = &at
		}
		if value.Valid {
			l.Values = append(l.Values, int(value.Int64))
		}
		limits[name] = l
	}
	return limits, rows.Err()
}

func (s *store) connected() (yes bool, err error) {
	err = s.QueryRow("SELECT EXISTS (SELECT * FROM connection)").Scan(&yes)
	return yes, err
}

func (s *store) saveConnection(v *vault, c connection) error {
	key, err := json.Marshal(c.key)
	if err != nil {
		return err
	}
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The kit names the storage, so it has to be downloaded again, and is final once confirmed.
	if _, err := tx.Exec("DELETE FROM recovery_kit WHERE confirmed_at IS NULL"); err != nil {
		return err
	}
	var confirmed bool
	if err := tx.QueryRow("SELECT EXISTS (SELECT * FROM recovery_kit)").Scan(&confirmed); err != nil {
		return err
	}
	if confirmed {
		return errKitConfirmed
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO secrets (name, value) VALUES (?, ?)", backupKeySecret, v.seal(backupKeySecret, key))
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO connection (id, settings_block, tested_at) VALUES (1, ?, ?)", c.settingsBlock, c.lastTest.TestedAt.Unix())
	if err != nil {
		return err
	}
	if err := writeLastTest(tx, c.lastTest); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) saveLastTest(t lastTest) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeLastTest(tx, t); err != nil {
		return err
	}
	return tx.Commit()
}

// writeLastTest replaces the last test of the connection, which must exist.
func writeLastTest(tx *sql.Tx, t lastTest) error {
	var title, text any
	if t.Problem != nil {
		title, text = t.Problem.Title, t.Problem.Text
	}
	_, err := tx.Exec("UPDATE connection SET tested_at = ?, problem_title = ?, problem_text = ?", t.TestedAt.Unix(), title, text)
	if err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM limit_values; DELETE FROM limits"); err != nil {
		return err
	}
	for name, l := range t.Limits {
		var readAt any
		if l.ReadAt != nil {
			readAt = l.ReadAt.Unix()
		}
		if _, err := tx.Exec("INSERT INTO limits (name, read_at, failed) VALUES (?, ?, ?)", name, readAt, l.Failed); err != nil {
			return err
		}
		for n, value := range l.Values {
			if _, err := tx.Exec("INSERT INTO limit_values (name, position, value) VALUES (?, ?, ?)", name, n, value); err != nil {
				return err
			}
		}
	}
	return nil
}
