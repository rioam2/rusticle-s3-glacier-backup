package service

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// This file keeps the settings copy on AWS up to date. A save only replaces the copy that Rusticle knows, so it
// never overwrites one from another install.

const (
	copyKey        = "settings"  // the object in the settings bucket. scripts/simulate-policies.sh names it too
	copyLookEvery  = time.Minute // for changes that nobody reported
	copyAlertAfter = maxDelay    // while saves keep failing
	copyTries      = 3           // in a row, each after looking at what is on AWS
	maxCopySize    = 16 << 20    // bytes. Anyone with the backup key could put something huge there
	copyTitle      = "The settings copy is not saved"
	copySafe       = storedSafe + " Backups go on, and this NAS still has every setting."
)

// wakeSettings says that settings may have changed, or that saving them may work now.
func (s *Service) wakeSettings() {
	select {
	case s.settingsDue <- struct{}{}:
	default: // it is already told
	}
}

// followSettings saves the settings copy after changes, until the service stops. Nothing waits for it.
func (s *Service) followSettings() {
	select {
	case <-s.released:
	case <-s.runsContext.Done():
		return
	}
	var looked time.Time
	var failed resend
	for woken := true; ; {
		now := s.now()
		if age := now.Sub(looked); woken || (age >= copyLookEvery || age < 0) && failed.due(now) {
			looked = now
			err := s.saveSettings(s.runsContext)
			if s.runsContext.Err() != nil {
				return
			}
			if err == nil {
				failed = resend{}
			} else {
				failed.countTry(now)
				s.noteCopyProblem(err, now)
			}
		}
		select {
		case <-s.settingsDue:
			woken = true
		case <-time.After(time.Second):
			woken = false
		case <-s.runsContext.Done():
			return
		}
	}
}

// copyProblem is why the settings copy was not saved, for the user.
type copyProblem struct {
	text   string
	urgent bool // trying again won't help
}

func (p copyProblem) Error() string { return p.text }

func (s *Service) noteCopyProblem(err error, now time.Time) {
	s.log.Printf("the settings copy was not saved: %v", err)
	var p copyProblem
	if !errors.As(err, &p) {
		p.text = "Rusticle ran into a problem of its own. " + copySafe + " The container log says what happened. Rusticle also keeps trying by itself."
	}
	alertAt := now.Add(copyAlertAfter)
	if p.urgent {
		alertAt = now
	}
	if err := s.db.saveCopyProblem(p.text, alertAt); err != nil {
		s.noteDatabase(err)
	}
}

// saveSettings does nothing if the copy has the current settings, or before setup is finished.
func (s *Service) saveSettings(ctx context.Context) error {
	confirmed, err := s.db.kitConfirmed()
	if err != nil || !confirmed {
		return err
	}
	settings, err := s.db.copiedSettings(s.now().Location())
	if err != nil {
		return err
	}
	for range copyTries {
		state, err := s.db.copyState()
		if err != nil {
			return err
		}
		if !state.behind(settings) {
			return s.db.clearCopyProblem()
		}
		// Only now, because most looks find nothing to save.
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
		password, err := s.db.repositoryPassword(s.vault)
		if err != nil {
			return err
		}
		bucket := copyBucket{newAWS(block.Region, s.awsEndpoint, c.key), block.SettingsBucket}
		refused := func(err error) error {
			return copyProblem{text: (&connectionTest{block: block}).fault(err, bucket.name).detail + " " + copySafe +
				" Test the connection to AWS in Settings. If it works, run “terraform apply” again, which restores what the backup key may do. Rusticle also keeps trying by itself."}
		}

		// A save keeps its ID until it is known to have arrived, because an answer can get lost.
		next := settingsCopy{cmp.Or(state.sending, rand.Text()), s.now().UTC().Truncate(time.Second), settings}
		data, err := sealCopy(next, password)
		if err != nil {
			return err
		}
		if err := s.db.sendingCopy(next.Save); err != nil {
			return err
		}
		etag, err := bucket.save(ctx, data, state.etag)
		if err == nil {
			return s.db.copySaved(next, etag)
		}
		if !slices.Contains([]string{"PreconditionFailed", "ConditionalRequestConflict", "NoSuchKey"}, errorCode(err)) {
			return refused(err)
		}

		data, etag, err = bucket.load(ctx)
		if errorCode(err) == "NoSuchKey" {
			// Nothing is there to overwrite. The next save only succeeds if that is still so.
			if err := s.db.copyGone(); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return refused(err)
		}
		found, err := openCopy(data, password)
		if err == nil && (found.Save == next.Save || found.Save == state.save) {
			if err := s.db.copySaved(found, etag); err != nil {
				return err
			}
			continue
		}
		what := "can't be used: "
		if err == nil {
			what = "is from another install, or from another copy of this config folder: "
			err = fmt.Errorf("it was saved on %s, and not by this one", utc(found.SavedAt))
		}
		return copyProblem{"The copy on AWS " + what + err.Error() + ". Rusticle doesn't overwrite it. " + copySafe +
			" Check whether another install uses the same storage. If one has taken over from this one, stop this one. If not, delete the file “" + copyKey +
			"” in the bucket " + bucket.name + " with your AWS admin access. Rusticle then saves a new copy, and AWS keeps the deleted one for the recovery window.", true}
	}
	return copyProblem{text: "The copy on AWS kept changing while Rusticle tried to save it. " + copySafe + " Check whether another install uses the same storage. Rusticle also keeps trying by itself."}
}

// copyBucket holds the settings copy.
type copyBucket struct {
	aws  awsClient
	name string
}

// save replaces the copy that S3 calls etag, or makes the first one if that is empty. Anything else there makes it fail.
func (b copyBucket) save(ctx context.Context, data []byte, etag string) (newTag string, err error) {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	in := &s3.PutObjectInput{Bucket: &b.name, Key: aws.String(copyKey), Body: bytes.NewReader(data)}
	if etag == "" {
		in.IfNoneMatch = aws.String("*")
	} else {
		in.IfMatch = &etag
	}
	out, err := b.aws.s3.PutObject(ctx, in)
	if err != nil {
		return "", err
	}
	return aws.ToString(out.ETag), nil
}

func (b copyBucket) load(ctx context.Context) (data []byte, etag string, err error) {
	ctx, cancel := context.WithTimeout(ctx, awsTimeout)
	defer cancel()
	out, err := b.aws.s3.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: aws.String(copyKey)})
	if err != nil {
		return nil, "", err
	}
	defer out.Body.Close()
	data, err = io.ReadAll(io.LimitReader(out.Body, maxCopySize)) // the rest would be missed when it is opened
	return data, aws.ToString(out.ETag), err
}

// copyConcern is nil while saves work.
func (s *Service) copyConcern() (*concern, error) {
	state, err := s.db.copyState()
	if err != nil || state.problem == "" {
		return nil, err
	}
	return &concern{attentionItem: attentionItem{copyTitle, state.problem}, event: "settings", silent: !isDue(time.Unix(state.alertAt, 0), s.now())}, nil
}

// copyStatus is what the overview shows.
type copyStatus struct {
	SavedAt *int64 `json:"savedAt"` // Unix seconds, null before the first save
	Status  string `json:"status"`  // saved, behind or failed
}

func (s *Service) copyStatus() (*copyStatus, error) {
	settings, err := s.db.copiedSettings(s.now().Location())
	if err != nil {
		return nil, err
	}
	state, err := s.db.copyState()
	if err != nil {
		return nil, err
	}
	status := &copyStatus{state.savedAt, "saved"}
	if state.problem != "" {
		status.Status = "failed"
	} else if state.behind(settings) {
		status.Status = "behind"
	}
	return status, nil
}

func (c copiedSettings) hash() string {
	text, _ := json.Marshal(c) // it has nothing that can't be written as JSON
	sum := sha256.Sum256(text)
	return hex.EncodeToString(sum[:])
}

// copiedSettings are the current ones.
// shortcut: the zone is "Local" if TZ is not set but the system has one, when Rusticle is run outside its container.
func (s *store) copiedSettings(zone *time.Location) (c copiedSettings, err error) {
	c = copiedSettings{Host: snapshotHost, TimeZone: zone.String(), Plans: []copiedPlan{}}
	limit, err := s.uploadLimit()
	if err != nil {
		return c, err
	}
	if limit > 0 {
		c.UploadLimit = &limit
	}
	if c.Docker, err = s.dockerEndpoint(); err != nil {
		return c, err
	}
	const drop = "(SELECT iif(" + passed + ", NULL, snapshot) FROM runs WHERE plan = plans.id AND snapshot IS NOT NULL ORDER BY id DESC LIMIT 1)"
	const reference = "(SELECT snapshot FROM runs WHERE plan = plans.id AND " + passed + " ORDER BY id DESC LIMIT 1)"
	rows, err := s.Query("SELECT label, " + drop + ", coalesce(" + reference + ", ''), " + planContainers + ", " + planSettingsColumns + " FROM plans ORDER BY id")
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var p copiedPlan
		var dropped sql.NullString
		var reference string
		if err := rows.Scan(append([]any{&p.Label, &dropped, &reference, &p.Containers}, p.columns()...)...); err != nil {
			return c, err
		}
		if dropped.Valid {
			p.Drop = &copiedDrop{dropped.String, reference}
		}
		c.Plans = append(c.Plans, p)
	}
	return c, rows.Err()
}

// copyState is what this install knows about the copy. Texts are empty if there is nothing to say.
type copyState struct {
	save, settings, etag, sending, problem string
	savedAt                                *int64
	alertAt                                int64
}

// behind is also true while a save may have arrived, because nobody knows then what the copy holds.
func (c copyState) behind(now copiedSettings) bool {
	return c.sending != "" || c.settings != now.hash()
}

func (s *store) copyState() (c copyState, err error) {
	err = s.QueryRow("SELECT coalesce(save, ''), coalesce(settings, ''), coalesce(etag, ''), coalesce(sending, ''), coalesce(problem, ''), saved_at, coalesce(alert_at, 0) FROM settings_copy").
		Scan(&c.save, &c.settings, &c.etag, &c.sending, &c.problem, &c.savedAt, &c.alertAt)
	return c, err
}

func (s *store) sendingCopy(save string) error {
	_, err := s.Exec("UPDATE settings_copy SET sending = ?", save)
	return err
}

// copySaved notes that a save is on AWS.
func (s *store) copySaved(c settingsCopy, etag string) error {
	_, err := s.Exec("UPDATE settings_copy SET save = ?1, saved_at = ?2, settings = ?3, etag = ?4, sending = nullif(sending, ?1), problem = NULL, alert_at = NULL",
		c.Save, c.SavedAt.Unix(), c.Settings.hash(), etag)
	return err
}

func (s *store) copyGone() error {
	_, err := s.Exec("UPDATE settings_copy SET etag = NULL")
	return err
}

func (s *store) clearCopyProblem() error {
	_, err := s.Exec("UPDATE settings_copy SET problem = NULL, alert_at = NULL WHERE problem IS NOT NULL")
	return err
}

// saveCopyProblem keeps the time of the alert, unless this one is earlier.
func (s *store) saveCopyProblem(text string, alertAt time.Time) error {
	_, err := s.Exec("UPDATE settings_copy SET problem = ?1, alert_at = min(coalesce(alert_at, ?2), ?2)", text, alertAt.Unix())
	return err
}
