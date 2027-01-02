package service_test

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func openDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	// A service that runs may be writing.
	db, err := sql.Open("sqlite", path+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// edit changes a database file.
func edit(t *testing.T, path, query string) {
	t.Helper()
	db := openDB(t, path)
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatal(err)
	}
}

// undoLimit takes back the migration for how long containers stay stopped, and later ones.
const undoLimit = "ALTER TABLE plans DROP COLUMN stop_hours; ALTER TABLE runs DROP COLUMN started_early; "

// undoCopy takes back the migration for the settings copy, and later ones.
const undoCopy = undoLimit + "DROP TABLE settings_copy; "

// undoContainers takes back the migration for containers that stop during backups, and later ones.
const undoContainers = undoCopy + "ALTER TABLE queue DROP COLUMN due_at; ALTER TABLE plans DROP COLUMN run_late; DROP TABLE docker; DROP TRIGGER deleted_plans_stop_no_containers; DROP TABLE plan_containers; DROP TABLE stopped_containers; "

// undoLate takes back the migration for late plans, and later ones.
const undoLate = undoContainers + "DROP TABLE told; ALTER TABLE plans DROP COLUMN scheduled_at; "

// undoMissing takes back the migration for missing files, and later ones.
const undoMissing = undoLate + "ALTER TABLE queue DROP COLUMN allow_empty; ALTER TABLE runs DROP COLUMN found_empty; ALTER TABLE runs DROP COLUMN size; " +
	"ALTER TABLE runs DROP COLUMN drop_confirmed_at; ALTER TABLE runs DROP COLUMN dropped; "

// undoCancelling takes back the migrations for cancelled runs and the upload limit, and later ones.
const undoCancelling = undoMissing + "DROP TABLE upload_limit; ALTER TABLE runs DROP COLUMN step; ALTER TABLE runs DROP COLUMN cancelled_at; "

// undoRecovery takes back the migration for retries and missed backups, and later ones.
const undoRecovery = undoCancelling + "DROP TRIGGER deleted_plans_are_not_retried; DROP INDEX due_alerts; DROP INDEX one_retry_at_a_time; " +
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

	if v := schemaVersion(t, db); v != 15 {
		t.Errorf("database version = %d after start, want 15", v)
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

// The table of runs is made again to allow cancelled ones, so nothing in it may get lost.
func TestRunsFromBeforeCancellingAreKept(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "rusticle.db")
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(files) < 9 {
		t.Fatalf("migrations = %v, %v", files, err)
	}
	for _, name := range files[:8] {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		edit(t, db, string(text))
	}
	edit(t, db, `INSERT INTO plans (id, label, name, folders, exclusions, storage_class, saved_at) VALUES (1, 'x', 'Now', '["/source/b"]', '[]', 'GLACIER', 1893553445);
		INSERT INTO runs (id, plan, name, folders, exclusions, storage_class, started_at, ended_at, result, problem_title, problem_text, snapshot, files, changed, added, unread, output, queued_at, alert_due, retry, retry_at) VALUES
			(3, 1, 'Then', '["/source/a"]', '["*.tmp"]', 'GLACIER', 100, 200, 'succeededWithWarnings', 'title', 'text', 'abc', 5, 4, 3, 1, 'said', 90, 0, 2, NULL),
			(7, 1, 'Then', '["/source/a"]', '[]', 'GLACIER', 300, 400, 'failed', 'title', 'text', NULL, 0, 0, 0, 0, '', 300, 0, 1, 1893553500);
		INSERT INTO unread_files VALUES (3, 0, '/source/a/x', 'why');
		INSERT INTO alert_deliveries VALUES ('email', 3, 250, NULL);
		PRAGMA user_version = 8`)
	i := start(t, options(dir, newClock())).claim(t)
	r := i.run(t, 3)
	if r.Result != "succeededWithWarnings" || r.Plan != 1 || r.Settings.Name != "Then" || r.Settings.Folders[0] != "/source/a" || r.Settings.Exclusions[0] != "*.tmp" ||
		r.QueuedAt != 90 || r.StartedAt != 100 || r.EndedAt == nil || *r.EndedAt != 200 || r.Problem == nil || r.Problem.Title != "title" || r.Snapshot != "abc" ||
		r.Files != 5 || r.Changed != 4 || r.Added != 3 || r.Unread != 1 || r.Output != "said" || r.Retry != 2 || r.CancelledAt != nil ||
		len(r.UnreadFiles) != 1 || r.UnreadFiles[0].Path != "/source/a/x" {
		t.Errorf("run = %+v", r)
	}
	if r := i.run(t, 7); r.Result != "failed" || r.RetryAt == nil || *r.RetryAt != 1893553500 {
		t.Errorf("run that waits for its retry = %+v", r)
	}
	if a := i.alerts(t); a.Email.AcceptedAt == nil || *a.Email.AcceptedAt != 250 {
		t.Errorf("alerts = %+v", a)
	}
	// The rules around the table still hold.
	conn := openDB(t, db)
	defer conn.Close()
	for query, want := range map[string]string{
		"INSERT INTO runs (plan, name, folders, exclusions, storage_class, started_at, result) VALUES (1, '', '[]', '[]', 'GLACIER', 1, 'running'), (1, '', '[]', '[]', 'GLACIER', 1, 'running')": "UNIQUE",
		"UPDATE runs SET result = 'failed' WHERE id = 3": "CHECK",
	} {
		if _, err := conn.Exec(query); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want a refusal by %s", query, err, want)
		}
	}
	if _, err := conn.Exec("DELETE FROM plans"); err != nil {
		t.Fatal(err)
	}
	if r := i.run(t, 7); r.RetryAt != nil {
		t.Errorf("failed run of a deleted plan = %+v", r)
	}
}

func TestPlansFromBeforeLateAlertsAreJudgedByTheirOldRuns(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	db := filepath.Join(dir, "rusticle.db")
	files, err := filepath.Glob("migrations/*.sql")
	if err != nil || len(files) < 12 {
		t.Fatalf("migrations = %v, %v", files, err)
	}
	for _, name := range files[:11] {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		edit(t, db, string(text))
	}
	// It is 1893553445 now. The first plan's last good backup is 10 days old, and the second one's an hour.
	edit(t, db, `INSERT INTO plans (id, label, name, folders, exclusions, storage_class, saved_at, schedule_day, enabled) VALUES
			(1, 'x', 'Old', '["/source/a"]', '[]', 'GLACIER', 1892600000, NULL, 1),
			(2, 'y', 'Recent', '["/source/b"]', '[]', 'GLACIER', 1892600000, 2, 1),
			(3, 'z', 'Off', '["/source/c"]', '[]', 'GLACIER', 1892600000, NULL, 0),
			(4, 'w', 'New', '["/source/d"]', '[]', 'GLACIER', 1893553400, 2, 1);
		INSERT INTO runs (id, plan, name, folders, exclusions, storage_class, started_at, ended_at, result, snapshot, files, changed, added, unread, output, queued_at, alert_due, retry) VALUES
			(3, 1, 'Old', '["/source/a"]', '[]', 'GLACIER', 1892689000, 1892689445, 'succeeded', 'abc', 5, 4, 3, 0, '', 1892689000, 0, 0),
			(4, 2, 'Recent', '["/source/b"]', '[]', 'GLACIER', 1893549000, 1893549845, 'succeeded', 'def', 5, 4, 3, 0, '', 1893549000, 0, 0);
		PRAGMA user_version = 11`)
	i := start(t, options(dir, newClock())).claim(t)
	var got []string
	for _, p := range i.plans(t) {
		got = append(got, p.Name+" "+p.Health)
	}
	if want := []string{"Old late", "Recent healthy", "Off disabled", "New noBackupYet"}; !slices.Equal(got, want) {
		t.Errorf("plans = %v, want %v", got, want)
	}
	if r := i.run(t, 3); r.Result != "succeeded" || r.Snapshot != "abc" {
		t.Errorf("old run = %+v", r)
	}
}
