package service_test

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// edit changes a database file while no service uses it.
func edit(t *testing.T, path, query string) {
	t.Helper()
	db := openDB(t, path)
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// undoRecovery takes back the migration for retries and missed backups.
const undoRecovery = "DROP TRIGGER deleted_plans_are_not_retried; DROP INDEX due_alerts; DROP INDEX one_retry_at_a_time; " +
	"ALTER TABLE runs DROP COLUMN retry_at; ALTER TABLE runs DROP COLUMN retry; ALTER TABLE plans DROP COLUMN saved_at; "

// undoAlerts takes back the migration for alerts, and later ones.
const undoAlerts = undoRecovery + "DROP TABLE alert_deliveries; ALTER TABLE runs DROP COLUMN alert_due; "

func schemaVersion(t *testing.T, path string) (v int) {
	t.Helper()
	db := openDB(t, path)
	defer db.Close()
	if err := db.QueryRow("PRAGMA user_version").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// oldDatabase makes a config folder whose database is from before the first migration.
func oldDatabase(t *testing.T) (configDir, db string) {
	t.Helper()
	configDir = t.TempDir()
	db = filepath.Join(configDir, "rusticle.db")
	edit(t, db, "CREATE TABLE kept (word TEXT); INSERT INTO kept VALUES ('precious')")
	return configDir, db
}

func TestUpgradeCopiesDatabaseBeforeMigrating(t *testing.T) {
	configDir, db := oldDatabase(t)
	// A copy left by an earlier upgrade is out of date and must be replaced.
	copied := filepath.Join(configDir, "rusticle.db.v0.bak")
	if err := os.WriteFile(copied, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}

	start(t, options(configDir, newClock()))

	if v := schemaVersion(t, db); v != 8 {
		t.Errorf("database version = %d after start, want 8", v)
	}
	if v := schemaVersion(t, copied); v != 0 {
		t.Errorf("copy version = %d, want 0 from before the migration", v)
	}
	copyDB := openDB(t, copied)
	defer copyDB.Close()
	var word string
	if err := copyDB.QueryRow("SELECT word FROM kept").Scan(&word); err != nil || word != "precious" {
		t.Errorf("copy holds %q, %v", word, err)
	}
}

// The first release stored nothing, so its users set up Rusticle after upgrading.
func TestFirstReleaseUpgradesIntoSetup(t *testing.T) {
	configDir := t.TempDir()
	db := filepath.Join(configDir, "rusticle.db")
	edit(t, db, "PRAGMA user_version = 1")
	i := start(t, options(configDir, newClock())).claim(t)
	if a := i.send(t, "GET", "/api/session", nil); a.State != "connect" {
		t.Errorf("session = %+v after claiming", a)
	}
	if v := schemaVersion(t, db+".v1.bak"); v != 1 {
		t.Errorf("copy version = %d, want 1", v)
	}
}

// An install connected before recovery kits existed goes back to setup to save one.
func TestAConnectedInstallUpgradesIntoSavingTheKit(t *testing.T) {
	aws, dir := startStandIn(t), t.TempDir()
	i, s := launch(t, awsOptions(dir, aws))
	i.claim(t).connect(t, "/api/connection", connection())
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	edit(t, filepath.Join(dir, "rusticle.db"), undoAlerts+"DROP TABLE queue; DROP TABLE unread_files; DROP TABLE runs; DROP TABLE plans; DROP TABLE recovery_kit; PRAGMA user_version = 3")
	i = start(t, awsOptions(dir, aws))
	i.send(t, "POST", "/api/session", body{"password": password})
	if a := i.send(t, "GET", "/api/session", nil); a.State != "kit" {
		t.Errorf("session = %+v after upgrading, want kit", a)
	}
	_, kit := i.download(t, "")
	if got := i.confirmKit(t, kit); got != 204 {
		t.Errorf("confirming = %d, want 204", got)
	}
}

func TestOlderVersionRefusesNewerDatabase(t *testing.T) {
	configDir, db := oldDatabase(t)
	edit(t, db, "PRAGMA user_version = 999")
	before, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}

	s, err := service.Start(context.Background(), options(configDir, newClock()))
	if err == nil {
		s.Close()
		t.Fatal("started on a newer database")
	}
	for _, want := range []string{"newer version of Rusticle", "999", "nothing was changed"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err, want)
		}
	}
	after, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("the refused database was changed")
	}
	if entries, _ := os.ReadDir(configDir); len(entries) != 1 {
		t.Errorf("config folder holds %v, want only the database", entries)
	}
}

func TestFailedCopyStopsTheUpgrade(t *testing.T) {
	configDir, db := oldDatabase(t)
	// A folder in the copy's place makes the copy fail.
	if err := os.MkdirAll(filepath.Join(configDir, "rusticle.db.v0.bak", "x"), 0o700); err != nil {
		t.Fatal(err)
	}

	s, err := service.Start(context.Background(), options(configDir, newClock()))
	if err == nil {
		s.Close()
		t.Fatal("started without a copy of the database")
	}
	if v := schemaVersion(t, db); v != 0 {
		t.Errorf("database version = %d, want it left at 0", v)
	}
}

func TestUnusableDatabaseIsUnhealthy(t *testing.T) {
	overwrite := func(content []byte) func(string) error {
		return func(path string) error { return os.WriteFile(path, content, 0o600) }
	}
	for name, breakIt := range map[string]func(path string) error{
		"overwritten": overwrite(bytes.Repeat([]byte("x"), 4096)),
		"emptied":     overwrite(nil),
		"deleted":     os.Remove,
		// The other file is a good database, but the service still has the old one open.
		"replaced": func(path string) error {
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if err := os.WriteFile(path+".new", content, 0o600); err != nil {
				return err
			}
			return os.Rename(path+".new", path)
		},
	} {
		t.Run(name, func(t *testing.T) {
			configDir := t.TempDir()
			i := start(t, options(configDir, newClock()))
			if a := i.send(t, "GET", "/api/health", nil); a.status != 200 {
				t.Fatalf("health = %+v before the damage", a)
			}
			if err := breakIt(filepath.Join(configDir, "rusticle.db")); err != nil {
				t.Fatal(err)
			}

			for range 2 {
				if a := i.send(t, "GET", "/api/health", nil); a.status != 503 || a.Status != "unhealthy" {
					t.Errorf("health = %+v, want 503 unhealthy", a)
				}
			}
			if n := strings.Count(i.log.String(), "the database is damaged"); n != 1 {
				t.Errorf("the log gives the reason %d times, want once:\n%s", n, i.log)
			}
		})
	}
}
