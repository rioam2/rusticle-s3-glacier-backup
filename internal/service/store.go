package service

import (
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// Migrations run in name order. The database's user_version is the number already
// applied, so released files must never be changed, removed or reordered.
//
//go:embed migrations/*.sql
var migrations embed.FS

type store struct {
	*sql.DB
	path string
	file os.FileInfo // the file that was opened
}

// openStore opens the database in the config folder and brings it up to date.
func openStore(configDir string) (*store, error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return nil, err
	}
	path := databasePath(configDir)
	db, err := openDatabase(path)
	if err != nil {
		return nil, err
	}
	if err := migrate(db, path); err != nil {
		return nil, errors.Join(fmt.Errorf("database %s: %w", path, err), db.Close())
	}
	file, err := os.Stat(path)
	if err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return &store{db, path, file}, nil
}

func databasePath(configDir string) string { return filepath.Join(configDir, "rusticle.db") }

func openDatabase(path string) (*sql.DB, error) {
	// Transactions take the write lock at once, and wait for another process that holds it.
	db, err := sql.Open("sqlite", path+"?_txlock=immediate&_busy_timeout=5000")
	if err != nil {
		return nil, err
	}
	// One connection: the service never waits on its own locks, and only one page cache uses memory.
	db.SetMaxOpenConns(1)
	return db, nil
}

// check only reads. SQLite keeps reading a file after it is deleted or replaced,
// so the path must still lead to the file that was opened.
func (s *store) check() error {
	file, err := os.Stat(s.path)
	if err != nil {
		return err
	}
	if !os.SameFile(file, s.file) {
		return errors.New("the file was replaced while the service was running")
	}
	version, err := schemaVersion(s.DB)
	if err == nil && version == 0 {
		err = errors.New("it is empty")
	}
	return err
}

// begin starts a transaction for something that must not get lost, so the file has to be in place.
func (s *store) begin() (*sql.Tx, error) {
	if err := s.check(); err != nil {
		return nil, err
	}
	return s.Begin()
}

// probe finds out whether the database can be written, without changing it. Setting the version always
// writes, while SQLite skips an UPDATE that changes nothing and so doesn't notice a full disk.
func (s *store) probe() error {
	tx, err := s.begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", version)); err != nil {
		return err
	}
	return tx.Commit()
}

// reconnect makes the next use open the file again. A connection from while the disk was read-only stays read-only.
func (s *store) reconnect() {
	if s.check() == nil { // otherwise it would open another file, or make one
		s.SetMaxIdleConns(0)
		s.SetMaxIdleConns(1)
	}
}

func migrate(db *sql.DB, path string) error {
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return err
	}
	version, err := schemaVersion(db)
	if err != nil {
		return err
	}
	if version > len(files) {
		return fmt.Errorf("it was made by a newer version of Rusticle (database version %d, this version supports up to %d); nothing was changed, so start the newer version again", version, len(files))
	}
	if version == len(files) {
		return nil
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 0 {
		if err := copyDatabase(db, fmt.Sprintf("%s.v%d.bak", path, version)); err != nil {
			return fmt.Errorf("copy before upgrading: %w", err)
		}
	}
	// All or nothing: after a failure the database is still at the version of the copy.
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, f := range files[version:] {
		query, err := migrations.ReadFile("migrations/" + f.Name())
		if err != nil {
			return err
		}
		if _, err := tx.Exec(string(query)); err != nil {
			return fmt.Errorf("migration %s: %w", f.Name(), err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", len(files))); err != nil {
		return err
	}
	return tx.Commit()
}

// copyDatabase replaces dst only once the new copy is complete and on disk.
func copyDatabase(db *sql.DB, dst string) error {
	tmp := dst + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	if _, err := db.Exec("VACUUM INTO ?", tmp); err != nil {
		return err
	}
	if err := syncPath(tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	return syncPath(filepath.Dir(dst))
}

func syncPath(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

func schemaVersion(db *sql.DB) (v int, err error) {
	err = db.QueryRow("PRAGMA user_version").Scan(&v)
	return v, err
}

// adminPassword returns the stored hash, or "" while setup is unfinished.
func (s *store) adminPassword() (hash string, err error) {
	err = s.QueryRow("SELECT password FROM admin").Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hash, err
}

// createAdmin returns false if there already is an admin password.
func (s *store) createAdmin(hash string) (bool, error) {
	res, err := s.Exec("INSERT INTO admin (id, password) VALUES (1, ?) ON CONFLICT DO NOTHING", hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// resetPassword returns false if there is no admin password yet. A service may have the database open. It neither
// makes a database nor upgrades one, because that service could then no longer use it.
func resetPassword(configDir, hash string) (reset bool, err error) {
	path := databasePath(configDir)
	if _, err := os.Stat(path); err != nil {
		return false, fmt.Errorf("%w; if Rusticle runs with -config, put the same option before reset-password", err)
	}
	db, err := openDatabase(path)
	if err != nil {
		return false, err
	}
	defer db.Close()
	files, err := migrations.ReadDir("migrations")
	if err != nil {
		return false, err
	}
	version, err := schemaVersion(db)
	if err != nil {
		return false, err
	}
	if version != len(files) {
		return false, fmt.Errorf("the database is from another version of Rusticle (database version %d, this version uses %d); use the version that runs on it", version, len(files))
	}
	res, err := db.Exec("UPDATE admin SET password = ?", hash)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// changePassword returns false if old is no longer the stored hash.
func (s *store) changePassword(old, hash string) (bool, error) {
	res, err := s.Exec("UPDATE admin SET password = ? WHERE password = ?", hash, old)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
