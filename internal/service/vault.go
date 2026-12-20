package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// keyCheck is a secret without a value. Opening it proves that the key fits the database.
const keyCheck = "key-check"

// vault encrypts the secrets in the database.
type vault struct {
	aead      cipher.AEAD
	generated string // path of the key file, if Rusticle made it
}

// openVault reads the encryption key from keyFile, or from the config folder if that is empty.
// It makes a key only for a database that has never had one.
func openVault(db *store, configDir, keyFile string) (*vault, error) {
	// Under the write lock, so that two processes starting at once can't each make a key.
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var check []byte
	err = tx.QueryRow("SELECT value FROM secrets WHERE name = ?", keyCheck).Scan(&check)
	isNew := errors.Is(err, sql.ErrNoRows)
	if err != nil && !isNew {
		return nil, err
	}
	v := &vault{}
	if keyFile == "" {
		keyFile = filepath.Join(configDir, "encryption.key")
		v.generated = keyFile
	}
	text, err := os.ReadFile(keyFile)
	if isNew && v.generated != "" && errors.Is(err, fs.ErrNotExist) {
		text, err = createKey(keyFile)
	}
	if err != nil {
		advice := "the stored secrets can't be read without it, so put the same key back"
		if isNew && v.generated != "" {
			advice = "no secrets are stored yet; check that Rusticle can read and write the config folder, then start it again"
		} else if isNew {
			advice = "no secrets are stored yet, so make a key there with \"openssl rand -base64 32\", or leave out -key-file and Rusticle makes one in the config folder"
		}
		return nil, fmt.Errorf("encryption key: %w; %s", err, advice)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(text)))
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("encryption key %s: it must be 32 random bytes in base64, as made by \"openssl rand -base64 32\"", keyFile)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	if v.aead, err = cipher.NewGCMWithRandomNonce(block); err != nil {
		return nil, err
	}
	if isNew {
		if _, err := tx.Exec("INSERT INTO secrets (name, value) VALUES (?, ?)", keyCheck, v.seal(keyCheck, nil)); err != nil {
			return nil, err
		}
		return v, tx.Commit()
	}
	if _, err := v.open(keyCheck, check); err != nil {
		return nil, fmt.Errorf("encryption key %s: it is not the key this database was made with, so the stored secrets can't be read; put the same key back", keyFile)
	}
	return v, nil
}

// createKey puts a complete key in place or none.
func createKey(path string) ([]byte, error) {
	key := make([]byte, 32)
	rand.Read(key)
	text := []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	tmp := path + ".tmp"
	if err := os.RemoveAll(tmp); err != nil {
		return nil, err
	}
	if err := os.WriteFile(tmp, text, 0o600); err != nil {
		return nil, err
	}
	if err := syncPath(tmp); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, err
	}
	return text, syncPath(filepath.Dir(path))
}

// seal encrypts a secret. The name is bound to it, so stored secrets can't be swapped.
func (v *vault) seal(name string, secret []byte) []byte {
	return v.aead.Seal(nil, nil, secret, []byte(name))
}

func (v *vault) open(name string, sealed []byte) ([]byte, error) {
	return v.aead.Open(nil, nil, sealed, []byte(name))
}

// exposure says who else could read the key file, or nothing if nobody can. It reads the
// file's real owner and mode, because some NAS filesystems accept changes but ignore them.
func (v *vault) exposure() (title, problem string) {
	if v.generated == "" {
		return "", ""
	}
	info, err := os.Stat(v.generated)
	if err != nil {
		return "The encryption key file can't be checked", fmt.Sprintf("The encryption key file can't be checked: %v. Stored secrets stay usable until Rusticle restarts. Put the same file back first.", err)
	}
	owner, want := int(info.Sys().(*syscall.Stat_t).Uid), os.Geteuid()
	if owner == want && info.Mode().Perm()&0o077 == 0 {
		return "", ""
	}
	return "The encryption key file is not private", fmt.Sprintf("Others on this NAS may be able to read %s, which decrypts the stored secrets. It belongs to user %d with mode %04o, but should belong to user %d with mode 0600. Backups are not affected. "+
		"Correct the owner and mode. If they don't change, the disk ignores them: move the config folder to another disk, or supply the key as a Docker secret.", v.generated, owner, info.Mode().Perm(), want)
}
