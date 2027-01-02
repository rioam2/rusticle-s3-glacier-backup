package service

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"text/template"

	"github.com/rioam2/rusticle-s3-glacier-backup/docs"
	"github.com/rioam2/rusticle-s3-glacier-backup/scripts"
)

// kitFormat changes when a program that reads kits would no longer find the password or the
// settings block. Keep a sample of every format in testdata.
const kitFormat = 1

//go:embed recovery-kit.txt
var kitText string

var kitTemplate = template.Must(template.Must(template.New("kit").Parse(kitText)).New("steps").Parse(kitSteps()))

// kitSteps turns the restore guide into the kit's steps. The guide says what differs.
func kitSteps() string {
	_, steps, _ := strings.Cut(docs.RestoreGuide, "\"kit only\". -->\n\n")
	steps = regexp.MustCompile(`(?s)<!-- guide only -->\n.*?<!-- end -->\n`).ReplaceAllString(steps, "")
	steps = regexp.MustCompile(`(?s)<!-- kit only\n(.*?)-->\n`).ReplaceAllString(steps, "$1")
	return strings.NewReplacer(
		"rusticle-restore", "{{.UserNames.Restore}}",
		"](guides/", "](https://github.com/rioam2/rusticle-s3-glacier-backup/blob/main/docs/guides/",
	).Replace(steps)
}

type kitRepository struct {
	repository
	Name string
}

// writeKit expects a settings block that parseSettingsBlock accepted. Its names are safe in the kit's commands.
func writeKit(w io.Writer, settingsBlock, password string) error {
	block, plain, err := parseSettingsBlock(settingsBlock)
	if err != nil {
		return err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, []byte(plain), "", "  "); err != nil {
		return err
	}
	var repositories []kitRepository
	for _, r := range block.Repositories {
		repositories = append(repositories, kitRepository{r, classNames[r.Class]})
	}
	return kitTemplate.ExecuteTemplate(w, "kit", map[string]any{
		"Format": kitFormat, "Password": password, "SettingsBlock": indented.String(), "Region": block.Region, "Repositories": repositories,
		"UserNames": block.UserNames, "Thaw": scripts.Thaw,
	})
}

var errKitConfirmed = errors.New("the recovery kit is already confirmed")

func (s *Service) kitUnconfirmed(w http.ResponseWriter) bool {
	confirmed, err := s.db.kitConfirmed()
	if err != nil {
		s.fail(w, err)
		return false
	}
	if confirmed {
		refuse(w, http.StatusConflict, errKitConfirmed.Error())
		return false
	}
	return true
}

// repositoryPassword is for the setup page, until the user confirms that the kit is saved.
func (s *Service) repositoryPassword(w http.ResponseWriter, r *http.Request) {
	connected, err := s.db.connected()
	if err != nil {
		s.fail(w, err)
		return
	}
	if !connected {
		refuse(w, http.StatusConflict, notConnected)
		return
	}
	if !s.kitUnconfirmed(w) {
		return
	}
	password, err := s.db.repositoryPassword(s.vault)
	if err != nil {
		s.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"password": password})
}

// recoveryKit needs the admin password again once setup is finished.
func (s *Service) recoveryKit(w http.ResponseWriter, r *http.Request) {
	var in struct{ Password string }
	if !readJSON(w, r, &in) {
		return
	}
	confirmed, err := s.db.kitConfirmed()
	if err != nil {
		s.fail(w, err)
		return
	}
	if confirmed {
		if in.Password == "" { // a setup page that is still open, not an attempt
			refuse(w, http.StatusConflict, errKitConfirmed.Error())
			return
		}
		if !s.attempt(w, r, func() (bool, error) {
			hash, err := s.db.adminPassword()
			if err != nil {
				return false, err
			}
			return passwordMatches(in.Password, hash)
		}) {
			return
		}
	}
	c, err := s.db.connection(s.vault)
	if err != nil {
		s.fail(w, err)
		return
	}
	if c == nil {
		refuse(w, http.StatusConflict, notConnected)
		return
	}
	password, err := s.db.repositoryPassword(s.vault)
	if err != nil {
		s.fail(w, err)
		return
	}
	var kit bytes.Buffer
	if err := writeKit(&kit, c.settingsBlock, password); err != nil {
		s.fail(w, err)
		return
	}
	id, err := s.db.kitDownloaded(c.settingsBlock)
	if err != nil {
		s.fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="rusticle-recovery-kit.txt"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Rusticle-Kit", id) // confirmKit needs it
	w.Write(kit.Bytes())
}

// confirmKit records that the user saved the kit with this ID, which finishes setup.
func (s *Service) confirmKit(w http.ResponseWriter, r *http.Request) {
	var in struct{ Kit string }
	if !readJSON(w, r, &in) {
		return
	}
	done, err := s.db.confirmKit(in.Kit, s.now().Unix())
	if err != nil {
		s.fail(w, err)
		return
	}
	if !done {
		refuse(w, http.StatusConflict, "this is not the current recovery kit")
		return
	}
	s.wakeSettings()
	w.WriteHeader(http.StatusNoContent)
}

const repositoryPasswordSecret = "repository-password"

// repositoryPassword makes the password when it is first asked for. It never replaces one:
// that would leave every backup unreadable.
func (s *store) repositoryPassword(v *vault) (string, error) {
	tx, err := s.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var sealed []byte
	err = tx.QueryRow("SELECT value FROM secrets WHERE name = ?", repositoryPasswordSecret).Scan(&sealed)
	if err == nil {
		password, err := v.open(repositoryPasswordSecret, sealed)
		return string(password), err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var kitExists bool
	if err := tx.QueryRow("SELECT EXISTS (SELECT * FROM recovery_kit)").Scan(&kitExists); err != nil {
		return "", err
	}
	if kitExists {
		return "", errors.New("the repository password is missing from the database, but a recovery kit holds it; put back a copy of the config folder that has it")
	}
	password := rand.Text() // at least 128 random bits
	if _, err := tx.Exec("INSERT INTO secrets (name, value) VALUES (?, ?)", repositoryPasswordSecret, v.seal(repositoryPasswordSecret, []byte(password))); err != nil {
		return "", err
	}
	return password, tx.Commit()
}

// kitDownloaded returns the kit's ID, which stays the same until Rusticle is connected again. It
// is empty if the connection changed meanwhile, because the kit is then already outdated.
func (s *store) kitDownloaded(settingsBlock string) (id string, err error) {
	err = s.QueryRow(`INSERT INTO recovery_kit (id, kit) SELECT 1, ? FROM connection WHERE settings_block = ?
		ON CONFLICT DO UPDATE SET kit = kit RETURNING kit`, rand.Text(), settingsBlock).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// confirmKit returns false if this isn't the kit of the current connection.
func (s *store) confirmKit(kit string, at int64) (bool, error) {
	res, err := s.Exec("UPDATE recovery_kit SET confirmed_at = coalesce(confirmed_at, ?) WHERE kit = ?", at, kit)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// kitConfirmed says whether the user has saved the recovery kit. No backup may run before that.
func (s *store) kitConfirmed() (yes bool, err error) {
	err = s.QueryRow("SELECT EXISTS (SELECT * FROM recovery_kit WHERE confirmed_at IS NOT NULL)").Scan(&yes)
	return yes, err
}
