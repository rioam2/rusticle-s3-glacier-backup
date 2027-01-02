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
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	webhookTimeout = 10 * time.Second
	repeatAfter    = 3 * 24 * time.Hour // for a problem that goes on
	alertPause     = 10 * time.Second   // after an alert that could not be handled
)

// resendDelays are the waits before each new try of an alert that was not accepted. The last one repeats.
var resendDelays = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, maxDelay}

// resend is what happened to an alert so far. After a restart, the tries start again.
type resend struct {
	accepted    map[string]bool // by channel
	tries       int             // that a channel did not accept
	first, last time.Time
}

// answered notes who accepted the alert. done says whether nobody is left, or it was tried for long enough.
func (r *resend) answered(problems map[string]string, now time.Time) (done bool) {
	done = true
	for channel, problem := range problems {
		if problem == "" {
			r.accepted[channel] = true
		} else {
			done = false
		}
	}
	return done || r.countTry(now)
}

func (r *resend) due(now time.Time) bool {
	return r.tries == 0 || isDue(r.last.Add(resendDelays[min(r.tries, len(resendDelays))-1]), now)
}

// countTry counts one that a channel did not accept, and says whether it was the last. By then, a problem that
// goes on is sent as new.
func (r *resend) countTry(now time.Time) (giveUp bool) {
	if r.tries == 0 {
		r.first = now
	}
	r.tries, r.last = r.tries+1, now
	return now.Sub(r.first) >= repeatAfter
}

// containersEvent is about containers that a backup stopped and that are still down. See docker.go.
const containersEvent = "containers"

// alert is the JSON body that the webhook gets. README.md documents it.
type alert struct {
	Event   string    `json:"event"` // run, containers, stalled, late, alarm, address, settings, database or test
	Install string    `json:"install"`
	Time    time.Time `json:"time"`
	Plan    string    `json:"plan,omitempty"`
	Run     int64     `json:"run,omitempty"`
	Result  string    `json:"result,omitempty"` // failed, interrupted or succeededWithWarnings
	Title   string    `json:"title"`
	Text    string    `json:"text"`
	over    bool      // the problem ended before everyone was told
	plan    int64     // unless the database knows it from the run
}

func utc(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// email leaves the plan's name out of the subject, which has to be short ASCII text without line breaks.
func (a alert) email() (subject, text string) {
	subject, text = "Rusticle: test alert", a.Title+"\n\n"+a.Text+"\n\n"
	switch a.Event {
	case containersEvent:
		subject = "Rusticle: containers are still stopped"
		if a.over {
			subject = "Rusticle: containers no longer wait for Docker"
		}
		text += fmt.Sprintf("Plan: %s\nRun: %d\n", a.Plan, a.Run)
	case "stalled":
		subject = "Rusticle: a backup makes no progress"
		if a.over {
			subject = "Rusticle: a stalled backup is over"
		}
		text += fmt.Sprintf("Plan: %s\nRun: %d\n", a.Plan, a.Run)
	case "late":
		subject = "Rusticle: a backup is late"
		if a.over {
			subject = "Rusticle: a backup is no longer late"
		}
		text += fmt.Sprintf("Plan: %s\n", a.Plan)
	case "alarm":
		subject = "Rusticle: the missed-backup alarm is off"
		if a.over {
			subject = "Rusticle: the missed-backup alarm is on again"
		}
	case "address":
		subject = "Rusticle: confirm the address for AWS alerts"
		if a.over {
			subject = "Rusticle: the address for AWS alerts is confirmed"
		}
	case "settings":
		subject = "Rusticle: the settings copy is not saved"
		if a.over {
			subject = "Rusticle: the settings copy is saved again"
		}
	case "database":
		subject = "Rusticle: the database can't be written"
		if a.over {
			subject = "Rusticle: a problem with the database is over"
		}
	case "run":
		result := a.Result
		switch result {
		case "failed":
			subject = "Rusticle: a backup failed"
		case "interrupted":
			subject = "Rusticle: a backup was interrupted"
		default:
			result = "succeeded with warnings"
			subject = "Rusticle: a backup has warnings"
		}
		text += fmt.Sprintf("Plan: %s\nResult: %s\nRun: %d\n", a.Plan, result, a.Run)
	}
	return subject, text + fmt.Sprintf("Install: %s\nTime: %s\n", a.Install, utc(a.Time))
}

// wakeAlerts says that an alert may be due.
func (s *Service) wakeAlerts() {
	select {
	case s.alertDue <- struct{}{}:
	default: // it is already told
	}
}

// followAlerts sends the alerts that are due, until the service stops. Nothing waits for it, so
// a slow alert delays no backup.
func (s *Service) followAlerts() {
	tried := map[int64]*resend{} // by run
	// Read now and after each change, in case the database can't be read when an alert has to be sent.
	know := func() { s.knownWebhook(); s.knownConnection() }
	know()
	for {
		waiting := s.sendNotices()
		err := s.sendDueAlerts(tried)
		var again <-chan time.Time
		if err != nil {
			s.log.Printf("some alerts can't be handled yet: %v", err)
			again = time.After(alertPause)
		} else if waiting || len(tried) > 0 {
			again = time.After(time.Second)
		}
		select {
		case <-s.alertDue:
			know()
		case <-again:
		case <-s.runsContext.Done():
			return
		}
	}
}

// sendNotices sends the alerts that are only in memory. waiting says whether any is left.
func (s *Service) sendNotices() (waiting bool) {
	s.watch.Lock()
	notices := slices.Clone(s.notices)
	s.watch.Unlock()
	for _, n := range notices {
		now := s.now()
		if !n.due(now) {
			continue
		}
		s.watch.Lock()
		a := n.alert // it may be rewritten meanwhile
		s.watch.Unlock()
		problems, _ := s.sendAlert(s.runsContext, a, n.accepted) // no errors, because it is not in the database
		if s.runsContext.Err() != nil {
			return false
		}
		s.watch.Lock()
		n.problems = problems
		done := n.answered(problems, now)
		s.watch.Unlock()
		if n.lasting() {
			if done { // or it was tried for long enough
				for channel := range problems {
					n.accepted[channel] = true
				}
			}
			if err := s.db.saveTold(n.Event, n.plan, n.accepted); err != nil {
				s.noteDatabase(err)
				done = false // otherwise it would be sent again
			}
		}
		if done {
			s.watch.Lock()
			s.notices = slices.DeleteFunc(s.notices, func(other *notice) bool { return other == n })
			s.watch.Unlock()
		}
	}
	s.watch.Lock()
	defer s.watch.Unlock()
	return len(s.notices) > 0
}

// sendDueAlerts sends the alerts about runs. It goes on after one that can't be handled, and leaves that one due.
func (s *Service) sendDueAlerts(tried map[int64]*resend) error {
	s.watch.Lock()
	unwritable := s.unwritable != ""
	s.watch.Unlock()
	if unwritable {
		return nil // they are sent once the database can be written
	}
	due, err := s.db.dueAlerts()
	for _, run := range due {
		if s.runsContext.Err() != nil {
			return nil // the next start sends the rest
		}
		if e := s.sendDueAlert(run, tried); e != nil {
			err = errors.Join(err, fmt.Errorf("run %d: %w", run, e))
		}
	}
	return err
}

func (s *Service) sendDueAlert(run int64, tried map[int64]*resend) error {
	now := s.now()
	if tried[run] == nil {
		tried[run] = &resend{accepted: map[string]bool{}}
	} else if !tried[run].due(now) {
		return nil
	}
	if err := s.db.probe(); err != nil {
		s.noteDatabase(err)
		return err
	}
	runs, err := s.db.runs("id = ?", run)
	if err != nil || len(runs) == 0 {
		return err
	}
	r := runs[0]
	at := now // when an interruption was noticed, because nobody knows when it happened
	if r.Ended != nil {
		at = time.Unix(*r.Ended, 0)
	}
	a := alert{Event: "run", Install: s.install, Time: at.UTC(), Plan: r.Settings.Name, Run: r.ID, Result: r.Result}
	if r.Problem != nil {
		a.Title, a.Text = r.Problem.Title, r.Problem.Text
	}
	if r.Retry > 0 {
		a.Text += fmt.Sprintf(" Rusticle tried %d times.", r.Retry+1)
	}
	problems, err := s.sendAlert(s.runsContext, a, tried[run].accepted)
	if s.runsContext.Err() != nil {
		return nil // the next start sends what was cut off
	}
	if done := tried[run].answered(problems, now); err != nil || !done {
		return err
	}
	if _, err := s.db.Exec("UPDATE runs SET alert_due = 0 WHERE id = ?", run); err != nil {
		return err
	}
	delete(tried, run)
	return nil
}

// knownWebhook is the sealed address, or the last one that could be read, with why the database can't be read.
func (s *Service) knownWebhook() ([]byte, error) {
	webhook, err := s.db.webhook()
	s.watch.Lock()
	defer s.watch.Unlock()
	if err == nil {
		s.lastWebhook = webhook
	}
	return s.lastWebhook, err
}

// knownConnection is the connection to AWS, or the last one that could be read.
func (s *Service) knownConnection() (*connection, error) {
	c, err := s.db.connection(s.vault)
	s.watch.Lock()
	defer s.watch.Unlock()
	if err == nil {
		s.lastConnection = c
	} else if s.lastConnection != nil {
		err = nil
	}
	return s.lastConnection, err
}

// sendAlert tries both channels at once. problems says why each did not accept the alert and what to do, and is
// empty for one that did. It skips the channels in accepted, and those that the database knows accepted it.
func (s *Service) sendAlert(ctx context.Context, a alert, accepted map[string]bool) (problems map[string]string, err error) {
	inDatabase := a.Event == "run" || a.Event == "test"
	webhook, err := s.knownWebhook()
	if err != nil && inDatabase {
		return nil, err
	}
	err = nil
	channels := map[string]func() string{"email": func() string { return s.sendEmail(ctx, a) }}
	if webhook != nil {
		channels["webhook"] = func() string { return s.sendWebhook(ctx, webhook, a) }
	}
	problems = map[string]string{}
	at := s.now().Unix()
	var mu sync.Mutex
	var sending sync.WaitGroup
	for channel, send := range channels {
		if accepted[channel] {
			continue
		}
		sending.Go(func() {
			if inDatabase {
				if known, e := s.db.alerted(channel, a.Run, at); known || e != nil {
					mu.Lock()
					defer mu.Unlock()
					err = errors.Join(err, e)
					return
				}
			}
			problem := send()
			if problem != "" && ctx.Err() != nil {
				return // cut off, which says nothing about the channel
			}
			if problem != "" {
				s.log.Printf("alert by %s was not accepted: %s", channel, problem)
			}
			var saved error
			if inDatabase {
				saved = s.db.recordAlert(channel, webhook, a.Run, at, problem)
			}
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
	c, err := s.knownConnection()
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
	s.watch.Lock()
	defer s.watch.Unlock()
	const after = " Then send a test alert under Alerts in Settings. Rusticle also tries again by itself for 3 days."
	for _, channel := range []string{"email", "webhook"} {
		about, problem := "", ""
		for _, n := range s.notices {
			if n.problems[channel] != "" {
				about, problem = "“"+n.Title+"”", n.problems[channel]
			}
		}
		if p, err := s.db.alertChannel(channel); err == nil && p.Last != nil {
			about, problem = "plan "+p.Last.Plan, p.Last.Problem
		}
		if problem != "" {
			items = append(items, attentionItem{"Alerts by " + channel + " fail", fmt.Sprintf(storedSafe+" The latest alert, about %s, was not accepted: %s", about, problem) + after})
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
		Text: "You asked Rusticle for this alert in its settings. Alerts about your backups arrive the same way."}, nil)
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
	s.wakeAlerts() // so that it knows the address
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) removeWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.db.saveWebhook(s.vault, ""); err != nil {
		s.fail(w, err)
		return
	}
	s.wakeAlerts() // so that it forgets the address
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
	if _, err := tx.Exec("DELETE FROM alert_deliveries WHERE channel = 'webhook'; DELETE FROM told WHERE channel = 'webhook'"); err != nil {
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

// alerted says whether a channel already accepted the alert about this run, or one about the same problem
// in the last days, if that went on since then. A failure or interruption is over once a backup has a new snapshot, and
// warnings are over after a backup without any, and a drop in files after one that passed. Files that were not skipped
// before, a drop that got larger and containers that had to start early are a new problem.
// Alerts from after now don't count: the clock was wrong then.
func (s *store) alerted(channel string, run, now int64) (bool, error) {
	rows, err := s.Query(`SELECT earlier.id = latest.id OR latest.dropped = 0, earlier.files, earlier.size, latest.files, latest.size, earlier.output, latest.output FROM runs AS latest JOIN runs AS earlier USING (plan, result)
		JOIN alert_deliveries ON alert_deliveries.run = earlier.id
		WHERE latest.id = ?1 AND channel = ?2 AND alert_deliveries.problem IS NULL AND (earlier.id = latest.id
			OR earlier.id < latest.id AND at > coalesce(latest.ended_at, ?4) - ?3 AND at <= ?4
			AND NOT EXISTS (SELECT * FROM runs AS good WHERE good.plan = latest.plan AND good.id BETWEEN earlier.id AND latest.id
				AND (good.result = 'succeeded' OR good.result = 'succeededWithWarnings' AND latest.result <> 'succeededWithWarnings'
					OR latest.dropped = 1 AND `+passed+`))
			AND iif(latest.result = 'failed', earlier.problem_title = latest.problem_title AND earlier.problem_text = latest.problem_text,
				earlier.unread >= latest.unread AND earlier.started_early >= latest.started_early AND NOT EXISTS (
					SELECT path FROM unread_files WHERE run = latest.id EXCEPT SELECT path FROM unread_files WHERE run = earlier.id)))`,
		run, channel, int64(repeatAfter.Seconds()), now)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var sameDrop bool
		var before, after contents
		var earlier, latest string
		if err := rows.Scan(&sameDrop, &before.files, &before.size, &after.files, &after.size, &earlier, &latest); err != nil {
			return false, err
		}
		if (sameDrop || !largeDrop(before, after)) && sameError(earlier, latest) {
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
