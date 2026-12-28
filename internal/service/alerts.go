package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	webhookTimeout = 10 * time.Second
	repeatAfter    = 3 * 24 * time.Hour // for a problem that goes on
)

// alert is the JSON body that the webhook gets. README.md documents it.
type alert struct {
	Event   string    `json:"event"` // run or test
	Install string    `json:"install"`
	Time    time.Time `json:"time"`
	Plan    string    `json:"plan,omitempty"`
	Run     int64     `json:"run,omitempty"`
	Result  string    `json:"result,omitempty"` // failed or succeededWithWarnings
	Title   string    `json:"title"`
	Text    string    `json:"text"`
}

// email leaves the plan's name out of the subject, which has to be short ASCII text without line breaks.
func (a alert) email() (subject, text string) {
	subject, text = "Rusticle: test alert", a.Title+"\n\n"+a.Text+"\n\n"
	if a.Event == "run" {
		result := "failed"
		subject = "Rusticle: a backup failed"
		if a.Result == "succeededWithWarnings" {
			result = "succeeded with warnings"
			subject = "Rusticle: a backup has warnings"
		}
		text += fmt.Sprintf("Plan: %s\nResult: %s\nRun: %d\n", a.Plan, result, a.Run)
	}
	return subject, text + fmt.Sprintf("Install: %s\nTime: %s\n", a.Install, a.Time.Format("2006-01-02 15:04 UTC"))
}

// followAlerts sends the alerts that are due, until the service stops. Nothing waits for it, so
// a slow alert delays no backup.
func (s *Service) followAlerts() {
	for {
		if err := s.sendDueAlerts(); err != nil {
			s.log.Printf("alerts wait until the next run ends: %v", err)
		}
		select {
		case <-s.alertDue:
		case <-s.runsContext.Done():
			return
		}
	}
}

func (s *Service) sendDueAlerts() error {
	for {
		due, err := s.db.runs("id = (SELECT min(id) FROM runs WHERE alert_due = 1)")
		if err != nil || len(due) == 0 {
			return err
		}
		r := due[0]
		_, err = s.sendAlert(s.runsContext, alert{"run", s.install, time.Unix(*r.Ended, 0).UTC(), r.Settings.Name, r.ID, r.Result, r.Problem.Title, r.Problem.Text})
		if err != nil {
			return err
		}
		if s.runsContext.Err() != nil {
			return nil // the next start sends what was cut off
		}
		if _, err := s.db.Exec("UPDATE runs SET alert_due = 0 WHERE id = ?", r.ID); err != nil {
			return err
		}
	}
}

// sendAlert tries both paths at once. problems says why each did not accept the alert, and is empty for one that did.
func (s *Service) sendAlert(ctx context.Context, a alert) (problems map[string]string, err error) {
	address, err := s.db.webhook(s.vault)
	if err != nil {
		return nil, err
	}
	paths := map[string]func() string{"email": func() string { return s.sendEmail(ctx, a) }}
	if address != "" {
		paths["webhook"] = func() string { return s.sendWebhook(ctx, address, a) }
	}
	problems = map[string]string{}
	at := s.now().Unix()
	var mu sync.Mutex
	var sending sync.WaitGroup
	for path, send := range paths {
		sending.Go(func() {
			if known, e := s.db.alerted(path, a.Run); known || e != nil {
				mu.Lock()
				defer mu.Unlock()
				err = errors.Join(err, e)
				return
			}
			problem := send()
			if problem != "" && ctx.Err() != nil {
				return // cut off, which says nothing about the path
			}
			if problem != "" {
				s.log.Printf("alert by %s was not accepted: %s", path, problem)
			}
			saved := s.db.recordAlert(path, a.Run, at, problem)
			mu.Lock()
			defer mu.Unlock()
			problems[path], err = problem, errors.Join(err, saved)
		})
	}
	sending.Wait()
	return problems, err
}

func (s *Service) sendEmail(ctx context.Context, a alert) (problem string) {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	c, err := s.db.connection(s.vault)
	if err == nil && c == nil {
		err = errors.New(notConnected)
	}
	if err != nil {
		s.log.Printf("alert by email: %v", err)
		return "Rusticle could not read its connection to AWS"
	}
	block, _, err := parseSettingsBlock(c.settingsBlock)
	if err != nil {
		return "the stored settings block can't be used"
	}
	topic, err := newAWS(block.Region, s.awsEndpoint, c.key).alertTopic(ctx)
	if err == nil {
		subject, text := a.email()
		err = publish(ctx, block.Region, s.awsEndpoint, c.key, topic, subject, text)
	}
	switch code := errorCode(err); {
	case err == nil:
		return ""
	case err == errNoTopic:
		return err.Error()
	case code != "":
		return "AWS answered with the error " + code
	}
	return "AWS could not be reached"
}

// sendWebhook never passes on an error's own text, because that holds the address, which is a secret.
func (s *Service) sendWebhook(ctx context.Context, address string, a alert) (problem string) {
	ctx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()
	body, err := json.Marshal(a)
	if err != nil {
		return "the alert could not be written"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(body))
	if err != nil {
		return "the address can't be used"
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := direct.Do(req)
	var name *net.DNSError
	var certificate *tls.CertificateVerificationError
	switch {
	case ctx.Err() != nil:
		return fmt.Sprintf("it did not answer within %.0f seconds", webhookTimeout.Seconds())
	case errors.As(err, &name):
		return "the name in its address was not found"
	case errors.As(err, &certificate):
		return "its certificate is not valid, or this container doesn't trust it"
	case err != nil:
		return "it could not be reached"
	}
	res.Body.Close() // unread, so its size and speed don't matter
	if res.StatusCode/100 == 3 {
		return fmt.Sprintf("it answered %d and points to another address, which Rusticle doesn't follow", res.StatusCode)
	}
	if res.StatusCode/100 != 2 {
		return fmt.Sprintf("it answered %d", res.StatusCode)
	}
	return ""
}

// direct doesn't follow redirects, so alerts reach only AWS and the address that the user entered.
var direct = http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// alertPath is what a path answered to the latest alerts. Failures count from the last one it accepted.
type alertPath struct {
	Accepted *int64        `json:"acceptedAt"` // Unix seconds, also for a test alert
	Failures int           `json:"failures"`
	Last     *alertFailure `json:"lastFailure"`
}

type alertFailure struct {
	Run     int64  `json:"run"`
	Plan    string `json:"plan"`
	Result  string `json:"result"`
	At      int64  `json:"at"`
	Problem string `json:"problem"`
}

// alerts is what the settings page shows. It never holds the webhook's address.
func (s *Service) alerts(w http.ResponseWriter, r *http.Request) {
	email, err := s.db.alertPath("email")
	if err != nil {
		s.fail(w, err)
		return
	}
	var webhook *alertPath
	address, err := s.db.webhook(s.vault)
	if err == nil && address != "" {
		webhook, err = s.db.alertPath("webhook")
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"install": s.install, "email": email, "webhook": webhook})
}

// alertFailures is for the bell, because an alert that doesn't arrive can't tell anyone.
func (s *Service) alertFailures() (items []attentionItem) {
	for _, path := range []string{"email", "webhook"} {
		if p, err := s.db.alertPath(path); err == nil && p.Last != nil {
			items = append(items, attentionItem{"Alerts by " + path + " fail", fmt.Sprintf("The latest alert, about plan %s, was not accepted: %s. Your backups are not affected. Open Alerts in Settings to correct it, then send a test alert.", p.Last.Plan, p.Last.Problem)})
		}
	}
	return items
}

// testAlert answers with why each path did not accept a test alert. A path that did has an empty text.
func (s *Service) testAlert(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer context.AfterFunc(s.runsContext, cancel)() // it must not hold up stopping
	problems, err := s.sendAlert(ctx, alert{Event: "test", Install: s.install, Time: s.now().UTC(), Title: "Test alert",
		Text: "You asked Rusticle for this alert in its settings. Alerts about your backups arrive the same way."})
	if err != nil {
		s.fail(w, err)
		return
	}
	if s.runsContext.Err() != nil {
		refuse(w, http.StatusServiceUnavailable, errStopping.Error())
		return
	}
	writeJSON(w, http.StatusOK, problems)
}

// setWebhook accepts addresses on the home network too: only the signed-in admin can set one, and
// nothing from its answer is shown but the status code.
func (s *Service) setWebhook(w http.ResponseWriter, r *http.Request) {
	var in struct{ Address string }
	if !readJSON(w, r, &in) {
		return
	}
	address := strings.TrimSpace(in.Address)
	// Its error is left out because it holds the address.
	if u, err := url.Parse(address); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" {
		refuse(w, http.StatusBadRequest, "enter a full address that starts with https:// or http://")
		return
	}
	if err := s.db.saveWebhook(s.vault, address); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) removeWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.db.saveWebhook(s.vault, ""); err != nil {
		s.fail(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

const webhookSecret = "webhook"

// webhook returns the address, or "" if there is none.
func (s *store) webhook(v *vault) (address string, err error) {
	var sealed []byte
	err = s.QueryRow("SELECT value FROM secrets WHERE name = ?", webhookSecret).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	plain, err := v.open(webhookSecret, sealed)
	return string(plain), err
}

// saveWebhook removes the webhook if address is empty. It also forgets what the old one accepted or refused.
func (s *store) saveWebhook(v *vault, address string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM alert_deliveries WHERE path = 'webhook'"); err != nil {
		return err
	}
	if _, err := tx.Exec("DELETE FROM secrets WHERE name = ?", webhookSecret); err != nil {
		return err
	}
	if address != "" {
		if _, err := tx.Exec("INSERT INTO secrets (name, value) VALUES (?, ?)", webhookSecret, v.seal(webhookSecret, []byte(address))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// alerted says whether a path already accepted an alert about the problem of this run in the last
// days, and the problem went on since then. A failure is over once a backup has a new snapshot, and
// warnings are over after a backup without any. Files that were not skipped before are a new problem.
func (s *store) alerted(path string, run int64) (bool, error) {
	rows, err := s.Query(`SELECT earlier.output, latest.output FROM runs AS latest JOIN runs AS earlier USING (plan, result)
		JOIN alert_deliveries ON alert_deliveries.run = earlier.id
		WHERE latest.id = ? AND earlier.id <= latest.id AND path = ? AND alert_deliveries.problem IS NULL AND at > latest.ended_at - ?
		AND NOT EXISTS (SELECT * FROM runs AS good WHERE good.plan = latest.plan AND good.id BETWEEN earlier.id AND latest.id
			AND (good.result = 'succeeded' OR good.result = 'succeededWithWarnings' AND latest.result = 'failed'))
		AND iif(latest.result = 'failed', earlier.problem_title = latest.problem_title AND earlier.problem_text = latest.problem_text,
			earlier.unread >= latest.unread AND NOT EXISTS (
				SELECT path FROM unread_files WHERE run = latest.id EXCEPT SELECT path FROM unread_files WHERE run = earlier.id))`,
		run, path, int64(repeatAfter.Seconds()))
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var earlier, latest string
		if err := rows.Scan(&earlier, &latest); err != nil {
			return false, err
		}
		if sameError(earlier, latest) {
			return true, nil
		}
	}
	return false, rows.Err()
}

// recordAlert keeps what a path answered. run is 0 for a test alert, which counts only if it was accepted.
func (s *store) recordAlert(path string, run, at int64, problem string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if problem == "" { // the path works again, and only the latest test matters
		if _, err := tx.Exec("DELETE FROM alert_deliveries WHERE path = ? AND (problem IS NOT NULL OR run IS NULL)", path); err != nil {
			return err
		}
	} else if run == 0 {
		return nil
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO alert_deliveries (path, run, at, problem) VALUES (?, nullif(?, 0), ?, nullif(?, ''))", path, run, at, problem)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) alertPath(path string) (*alertPath, error) {
	p := &alertPath{}
	if err := s.QueryRow("SELECT max(at) FROM alert_deliveries WHERE path = ? AND problem IS NULL", path).Scan(&p.Accepted); err != nil {
		return nil, err
	}
	f := &alertFailure{}
	err := s.QueryRow(`SELECT count(*) OVER (), runs.id, name, result, at, problem FROM alert_deliveries JOIN runs ON runs.id = run
		WHERE path = ? AND problem IS NOT NULL ORDER BY runs.id DESC LIMIT 1`, path).Scan(&p.Failures, &f.Run, &f.Plan, &f.Result, &f.At, &f.Problem)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.Last = f
	return p, err
}
