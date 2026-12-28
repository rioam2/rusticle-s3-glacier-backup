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
	alertPause     = 10 * time.Second   // after an alert that could not be handled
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
		var again <-chan time.Time
		if err := s.sendDueAlerts(); err != nil {
			s.log.Printf("some alerts can't be handled yet: %v", err)
			again = time.After(alertPause)
		}
		select {
		case <-s.alertDue:
		case <-again:
		case <-s.runsContext.Done():
			return
		}
	}
}

// sendDueAlerts goes on after an alert that can't be handled, and leaves that one due.
func (s *Service) sendDueAlerts() error {
	due, err := s.db.dueAlerts()
	for _, run := range due {
		if s.runsContext.Err() != nil {
			return nil // the next start sends the rest
		}
		if e := s.sendDueAlert(run); e != nil {
			err = errors.Join(err, fmt.Errorf("run %d: %w", run, e))
		}
	}
	return err
}

func (s *Service) sendDueAlert(run int64) error {
	// This changes nothing. But if nothing can be saved, the alert would go out again after each pause.
	if _, err := s.db.Exec("UPDATE runs SET alert_due = 1 WHERE id = ?", run); err != nil {
		return err
	}
	runs, err := s.db.runs("id = ?", run)
	if err != nil || len(runs) == 0 {
		return err
	}
	r := runs[0]
	a := alert{Event: "run", Install: s.install, Time: time.Unix(*r.Ended, 0).UTC(), Plan: r.Settings.Name, Run: r.ID, Result: r.Result}
	if r.Problem != nil {
		a.Title, a.Text = r.Problem.Title, r.Problem.Text
	}
	if _, err := s.sendAlert(s.runsContext, a); err != nil {
		return err
	}
	if s.runsContext.Err() != nil {
		return nil // the next start sends what was cut off
	}
	_, err = s.db.Exec("UPDATE runs SET alert_due = 0 WHERE id = ?", run)
	return err
}

// sendAlert tries both channels at once. problems says why each did not accept the alert and what to do, and is
// empty for one that did.
func (s *Service) sendAlert(ctx context.Context, a alert) (problems map[string]string, err error) {
	webhook, err := s.db.webhook()
	if err != nil {
		return nil, err
	}
	channels := map[string]func() string{"email": func() string { return s.sendEmail(ctx, a) }}
	if webhook != nil {
		channels["webhook"] = func() string { return s.sendWebhook(ctx, webhook, a) }
	}
	problems = map[string]string{}
	at := s.now().Unix()
	var mu sync.Mutex
	var sending sync.WaitGroup
	for channel, send := range channels {
		sending.Go(func() {
			if known, e := s.db.alerted(channel, a.Run, at); known || e != nil {
				mu.Lock()
				defer mu.Unlock()
				err = errors.Join(err, e)
				return
			}
			problem := send()
			if problem != "" && ctx.Err() != nil {
				return // cut off, which says nothing about the channel
			}
			if problem != "" {
				s.log.Printf("alert by %s was not accepted: %s", channel, problem)
			}
			saved := s.db.recordAlert(channel, webhook, a.Run, at, problem)
			mu.Lock()
			defer mu.Unlock()
			problems[channel], err = problem, errors.Join(err, saved)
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
	var block settingsBlock
	if err == nil {
		block, _, err = parseSettingsBlock(c.settingsBlock)
	}
	if err != nil {
		s.log.Printf("alert by email: %v", err)
		return "Rusticle could not read its connection to AWS. Read the container log, which says why."
	}
	client := newAWS(block.Region, s.awsEndpoint, c.key)
	topic, err := client.alertTopic(ctx)
	if err == nil {
		subject, text := a.email()
		err = client.publish(ctx, topic, subject, text)
	}
	switch code := errorCode(err); {
	case err == nil:
		return ""
	case err == errNoTopic:
		return err.Error()
	case code != "":
		return "AWS answered with the error " + code + ". Test the connection to AWS in Settings. If it works, run “terraform apply” again, which restores what the backup key may do."
	}
	return "AWS could not be reached. Check this NAS's internet connection."
}

// sendWebhook never passes on an error's own text, because that holds the address, which is a secret.
func (s *Service) sendWebhook(ctx context.Context, sealed []byte, a alert) (problem string) {
	address, err := s.vault.open(webhookSecret, sealed)
	if err != nil {
		return "Rusticle could not read the stored address. Enter the address again."
	}
	ctx, cancel := context.WithTimeout(ctx, webhookTimeout)
	defer cancel()
	const check = " Check the address and that this NAS can reach it."
	body, err := json.Marshal(a)
	if err != nil {
		return "the alert could not be written. Report this as a bug."
	}
	req, err := http.NewRequestWithContext(ctx, "POST", string(address), bytes.NewReader(body))
	if err != nil {
		return "the address can't be used. Enter the address again."
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := direct.Do(req)
	var name *net.DNSError
	var certificate *tls.CertificateVerificationError
	switch {
	case ctx.Err() != nil:
		return fmt.Sprintf("it did not answer within %.0f seconds.", webhookTimeout.Seconds()) + check
	case errors.As(err, &name):
		return "the name in its address was not found." + check
	case errors.As(err, &certificate):
		return "its certificate is not valid, or this container doesn't trust it. Give the service a certificate that public authorities trust. On your home network, an http:// address works too."
	case err != nil:
		return "it could not be reached." + check
	}
	res.Body.Close() // unread, so its size and speed don't matter
	switch res.StatusCode / 100 {
	case 2:
		return ""
	case 3:
		return fmt.Sprintf("it answered %d and points to another address, which Rusticle doesn't follow. Enter the address it points to.", res.StatusCode)
	case 5:
		return fmt.Sprintf("it answered %d. Check the service that gets the webhook.", res.StatusCode)
	}
	return fmt.Sprintf("it answered %d. Check the address, and that the service accepts Rusticle's JSON body.", res.StatusCode)
}

// alertChannel is what a channel answered to the latest alerts. Failures count from the last one it accepted.
type alertChannel struct {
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
	email, err := s.db.alertChannel("email")
	if err != nil {
		s.fail(w, err)
		return
	}
	var webhook *alertChannel
	address, err := s.db.webhook()
	if err == nil && address != nil {
		webhook, err = s.db.alertChannel("webhook")
	}
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"install": s.install, "email": email, "webhook": webhook})
}

// alertFailures is for the bell, because an alert that doesn't arrive can't tell anyone.
func (s *Service) alertFailures() (items []attentionItem) {
	for _, channel := range []string{"email", "webhook"} {
		if p, err := s.db.alertChannel(channel); err == nil && p.Last != nil {
			items = append(items, attentionItem{"Alerts by " + channel + " fail", fmt.Sprintf("Your backups are not affected. The latest alert, about plan %s, was not accepted: %s Then send a test alert under Alerts in Settings.", p.Last.Plan, p.Last.Problem)})
		}
	}
	return items
}

// testAlert answers with why each channel did not accept a test alert, and what to do. A channel that did has
// an empty text.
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

// webhook returns the sealed address, or nil if there is none. Sealing the same address again gives another value.
func (s *store) webhook() (sealed []byte, err error) {
	err = s.QueryRow("SELECT value FROM secrets WHERE name = ?", webhookSecret).Scan(&sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return sealed, err
}

// saveWebhook removes the webhook if address is empty. It also forgets what the old one accepted or refused.
func (s *store) saveWebhook(v *vault, address string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM alert_deliveries WHERE channel = 'webhook'"); err != nil {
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

// dueAlerts returns the runs that still need an alert, first to last.
func (s *store) dueAlerts() (runs []int64, err error) {
	rows, err := s.Query("SELECT id FROM runs WHERE alert_due = 1 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var run int64
		if err := rows.Scan(&run); err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, rows.Err()
}

// alerted says whether a channel already accepted an alert about the problem of this run in the last
// days, and the problem went on since then. A failure is over once a backup has a new snapshot, and
// warnings are over after a backup without any. Files that were not skipped before are a new problem.
// Alerts from after now don't count: the clock was wrong then.
func (s *store) alerted(channel string, run, now int64) (bool, error) {
	rows, err := s.Query(`SELECT earlier.output, latest.output FROM runs AS latest JOIN runs AS earlier USING (plan, result)
		JOIN alert_deliveries ON alert_deliveries.run = earlier.id
		WHERE latest.id = ? AND earlier.id <= latest.id AND channel = ? AND alert_deliveries.problem IS NULL AND at > latest.ended_at - ? AND at <= ?
		AND NOT EXISTS (SELECT * FROM runs AS good WHERE good.plan = latest.plan AND good.id BETWEEN earlier.id AND latest.id
			AND (good.result = 'succeeded' OR good.result = 'succeededWithWarnings' AND latest.result = 'failed'))
		AND iif(latest.result = 'failed', earlier.problem_title = latest.problem_title AND earlier.problem_text = latest.problem_text,
			earlier.unread >= latest.unread AND NOT EXISTS (
				SELECT path FROM unread_files WHERE run = latest.id EXCEPT SELECT path FROM unread_files WHERE run = earlier.id))`,
		run, channel, int64(repeatAfter.Seconds()), now)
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

// recordAlert keeps what a channel answered. run is 0 for a test alert, which counts only if it was accepted.
// An answer from a webhook that was replaced or removed in the meantime doesn't count.
func (s *store) recordAlert(channel string, webhook []byte, run, at int64, problem string) error {
	tx, err := s.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if channel == "webhook" {
		var current bool
		if err := tx.QueryRow("SELECT EXISTS (SELECT * FROM secrets WHERE name = ? AND value = ?)", webhookSecret, webhook).Scan(&current); err != nil || !current {
			return err
		}
	}
	if problem == "" { // the channel works again, and only the latest test matters
		if _, err := tx.Exec("DELETE FROM alert_deliveries WHERE channel = ? AND (problem IS NOT NULL OR run IS NULL)", channel); err != nil {
			return err
		}
	} else if run == 0 {
		return nil
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO alert_deliveries (channel, run, at, problem) VALUES (?, nullif(?, 0), ?, nullif(?, ''))", channel, run, at, problem)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (s *store) alertChannel(channel string) (*alertChannel, error) {
	p := &alertChannel{}
	if err := s.QueryRow("SELECT max(at) FROM alert_deliveries WHERE channel = ? AND problem IS NULL", channel).Scan(&p.Accepted); err != nil {
		return nil, err
	}
	f := &alertFailure{}
	err := s.QueryRow(`SELECT count(*) OVER (), runs.id, name, result, at, problem FROM alert_deliveries JOIN runs ON runs.id = run
		WHERE channel = ? AND problem IS NOT NULL ORDER BY runs.id DESC LIMIT 1`, channel).Scan(&p.Failures, &f.Run, &f.Plan, &f.Result, &f.At, &f.Problem)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	p.Last = f
	return p, err
}
