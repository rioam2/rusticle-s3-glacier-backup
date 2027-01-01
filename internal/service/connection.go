package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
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
	sealedKey     []byte // as stored. Sealing the same key again gives another value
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
	block, plain, err := parseSettingsBlock(in.SettingsBlock)
	if err != nil {
		refuseField(w, "settingsBlock", err.Error())
		return
	}
	key, ok := typedKey(w, in.KeyID, in.SecretKey)
	if !ok {
		return
	}
	c := connection{settingsBlock: plain, key: key}
	t := &connectionTest{block: block, safe: "Nothing was saved and no data was changed."}
	s.test(w, r, &c, t, setupChecks, func() error {
		if c.lastTest.Problem != nil {
			return nil
		}
		return s.db.saveConnection(s.vault, c)
	})
}

func refuseField(w http.ResponseWriter, field, reason string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"field": field, "error": reason + " Nothing was saved."})
}

// typedKey answers the request unless ok.
func typedKey(w http.ResponseWriter, id, secret string) (key backupKey, ok bool) {
	key = backupKey{strings.TrimSpace(id), strings.TrimSpace(secret)}
	switch {
	case key.ID == "":
		refuseField(w, "keyId", "Enter the backup key ID.")
	case key.Secret == "":
		refuseField(w, "secretKey", "Enter the backup secret key.")
	default:
		return key, true
	}
	return key, false
}

// retest tests the stored connection.
func (s *Service) retest(w http.ResponseWriter, r *http.Request) {
	c, block, ok := s.storedConnection(w)
	if !ok {
		return
	}
	t := &connectionTest{block: block, safe: "Your stored backups are not affected."}
	s.test(w, r, c, t, storedChecks, func() error { return s.db.saveLastTest(*c) })
}

// replaceKey tests another backup key, and saves it only if every check passes. A backup that is running goes on
// with the old key, because rustic got it when it started.
func (s *Service) replaceKey(w http.ResponseWriter, r *http.Request) {
	var in struct{ KeyID, SecretKey string }
	if !readJSON(w, r, &in) {
		return
	}
	key, ok := typedKey(w, in.KeyID, in.SecretKey)
	if !ok {
		return
	}
	c, block, ok := s.storedConnection(w)
	if !ok {
		return
	}
	if key.ID == c.key.ID { // the page would next say how to delete it
		refuseField(w, "keyId", "Rusticle already uses this key. Create a new one.")
		return
	}
	c.key = key
	t := &connectionTest{block: block, safe: "Rusticle keeps the current key, and no data was changed."}
	s.test(w, r, c, t, storedChecks, func() error {
		if c.lastTest.Problem != nil {
			return nil
		}
		if err := s.db.replaceKey(s.vault, *c); err != nil {
			return err
		}
		s.knownConnection() // alerts keep it for when the database can't be read
		return nil
	})
}

// storedConnection answers the request unless ok.
func (s *Service) storedConnection(w http.ResponseWriter) (c *connection, block settingsBlock, ok bool) {
	c, err := s.db.connection(s.vault)
	if err != nil {
		s.fail(w, err)
		return nil, block, false
	}
	if c == nil {
		refuse(w, http.StatusConflict, notConnected)
		return nil, block, false
	}
	if block, _, err = parseSettingsBlock(c.settingsBlock); err != nil {
		s.fail(w, err)
		return nil, block, false
	}
	return c, block, true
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
	s.wakeSettings() // what kept the settings copy from being saved may be over
	send(c.lastTest.Problem, c.lastTest.Problem == nil)
}

var limitNames = []string{"lockDays", "recoveryDays", "missedBackupHours", "massDeletion", "missedBackupAlarm", "alertAddresses"}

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

// followAWS reads the values from AWS once a day, until the service stops. Nothing waits for it.
func (s *Service) followAWS() {
	var looked, tried time.Time
	// Also after the clock was set back, because then nobody knows how old a value is.
	passed := func(since time.Time, wait time.Duration) bool {
		age := s.now().Sub(since)
		return age >= wait || age < 0
	}
	for {
		// The database is read only once in each minute.
		if passed(looked, time.Minute) && passed(tried, awsRetry) {
			looked = s.now()
			limits, err := s.db.limits()
			due := len(limits) > 0 // otherwise setup isn't finished
			due = due && slices.ContainsFunc(limitNames, func(name string) bool {
				l := limits[name]
				return l.Failed || l.ReadAt == nil || passed(*l.ReadAt, 24*time.Hour)
			})
			if err == nil && due {
				tried = looked
				err = s.readAWS(s.runsContext)
			}
			if err != nil && s.runsContext.Err() == nil {
				s.log.Printf("reading the values from AWS: %v", err)
			}
		}
		select {
		case <-time.After(time.Second):
		case <-s.runsContext.Done():
			return
		}
	}
}

// awsRetry is how long after a failed daily read Rusticle tries again. The UI knows it too.
const awsRetry = 15 * time.Minute

var errNotConnected = errors.New(notConnected)

// readAWS saves what AWS says about its limits and alarms now. What can't be read is no error, and keeps its last value.
func (s *Service) readAWS(ctx context.Context) error {
	c, err := s.db.connection(s.vault)
	if err != nil {
		return err
	}
	if c == nil {
		return errNotConnected
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	if err != nil {
		return err
	}
	old := c.lastTest.Limits
	c.lastTest.Problem = nil // AWS may answer again since the last test. This isn't saved
	s.updateLimits(ctx, c, &connectionTest{block: block, aws: newAWS(block.Region, s.awsEndpoint, c.key)})
	if ctx.Err() != nil || reflect.DeepEqual(old, c.lastTest.Limits) {
		return ctx.Err()
	}
	return s.db.ifCurrent(*c, func(tx *sql.Tx) error { return writeLimits(tx, c.lastTest.Limits) })
}

func (s *Service) refresh(w http.ResponseWriter, r *http.Request) {
	switch err := s.readAWS(r.Context()); {
	case errors.Is(err, errNotConnected):
		refuse(w, http.StatusConflict, notConnected)
	case err != nil:
		s.fail(w, err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

const backupKeySecret = "backup-key"

// connection returns nil before setup has connected Rusticle.
func (s *store) connection(v *vault) (*connection, error) {
	var c connection
	var testedAt int64
	var title, text sql.NullString
	err := s.QueryRow("SELECT settings_block, tested_at, problem_title, problem_text, value FROM connection JOIN secrets ON name = ?", backupKeySecret).
		Scan(&c.settingsBlock, &testedAt, &title, &text, &c.sealedKey)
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
	key, err := v.open(backupKeySecret, c.sealedKey)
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

// replaceKey fails if the key that c was read with is no longer the stored one.
func (s *store) replaceKey(v *vault, c connection) error {
	key, err := json.Marshal(c.key)
	if err != nil {
		return err
	}
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec("UPDATE secrets SET value = ? WHERE name = ? AND value = ?", v.seal(backupKeySecret, key), backupKeySecret, c.sealedKey)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, errors.New("the backup key was replaced elsewhere during the test, so this one was not saved"))
	}
	if err := writeLastTest(tx, c.lastTest); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) saveLastTest(c connection) error {
	return s.ifCurrent(c, func(tx *sql.Tx) error { return writeLastTest(tx, c.lastTest) })
}

// ifCurrent saves what AWS answered, unless the key that asked was replaced meanwhile.
func (s *store) ifCurrent(c connection, write func(*sql.Tx) error) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var current bool
	if err := tx.QueryRow("SELECT EXISTS (SELECT * FROM secrets WHERE name = ? AND value = ?)", backupKeySecret, c.sealedKey).Scan(&current); err != nil || !current {
		return err
	}
	if err := write(tx); err != nil {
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
	return writeLimits(tx, t.Limits)
}

func writeLimits(tx *sql.Tx, limits map[string]limit) error {
	if _, err := tx.Exec("DELETE FROM limit_values; DELETE FROM limits"); err != nil {
		return err
	}
	for name, l := range limits {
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
