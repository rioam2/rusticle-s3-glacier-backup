package service_test

import (
	"context"
	"encoding/base64"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rioam2/rusticle-s3-glacier-backup/internal/service"
)

func TestEncryptionKeyIsMadeOnceAndPrivate(t *testing.T) {
	o := options(t.TempDir(), newClock())
	path := filepath.Join(o.ConfigDir, "encryption.key")
	_, s := launch(t, o)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
	made, _ := os.ReadFile(path)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	i := start(t, o)
	if now, _ := os.ReadFile(path); string(now) != string(made) {
		t.Error("the key changed with a restart")
	}
	if strings.Contains(i.log.String(), "encryption.key") {
		t.Errorf("a private key file was reported:\n%s", i.log)
	}
}

func TestMissingOrWrongEncryptionKeyStopsTheService(t *testing.T) {
	otherKey := base64.StdEncoding.EncodeToString(make([]byte, 32))
	for name, c := range map[string]struct {
		breakIt func(path string) error
		want    string
	}{
		"missing": {os.Remove, "no such file"},
		"wrong":   {func(path string) error { return os.WriteFile(path, []byte(otherKey), 0o600) }, "not the key this database was made with"},
		"damaged": {func(path string) error { return os.WriteFile(path, nil, 0o600) }, "32 random bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			o := options(t.TempDir(), newClock())
			path := filepath.Join(o.ConfigDir, "encryption.key")
			_, s := launch(t, o)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			right, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.breakIt(path); err != nil {
				t.Fatal(err)
			}
			broken, _ := os.ReadFile(path)

			o.Log = log.New(&logBuffer{}, "", 0)
			s, err = service.Start(context.Background(), o)
			if err == nil {
				s.Close()
				t.Fatal("started without the right key")
			}
			if !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "put the same key back") && name != "damaged" {
				t.Errorf("error = %v", err)
			}
			if now, _ := os.ReadFile(path); string(now) != string(broken) {
				t.Error("the key file was replaced")
			}

			if err := os.WriteFile(path, right, 0o600); err != nil {
				t.Fatal(err)
			}
			start(t, o)
		})
	}
}

func TestEncryptionKeyFromADockerSecret(t *testing.T) {
	o := options(t.TempDir(), newClock())
	o.KeyFile = filepath.Join(t.TempDir(), "rusticle_key")
	if err := os.WriteFile(o.KeyFile, []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))+"\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	i := start(t, o).claim(t)
	if _, err := os.Stat(filepath.Join(o.ConfigDir, "encryption.key")); !os.IsNotExist(err) {
		t.Errorf("a key file was made beside the Docker secret: %v", err)
	}
	// Docker decides the owner and mode of a secret.
	if u, _ := i.follow(t)(); len(u.Attention) != 0 {
		t.Errorf("attention = %+v", u.Attention)
	}
}

func TestMissingDockerSecretIsNotReplaced(t *testing.T) {
	o := options(t.TempDir(), newClock())
	o.KeyFile, o.Log = filepath.Join(t.TempDir(), "rusticle_key"), log.New(&logBuffer{}, "", 0)
	s, err := service.Start(context.Background(), o)
	if err == nil {
		s.Close()
		t.Fatal("started without the key it was told to use")
	}
	if entries, _ := os.ReadDir(filepath.Dir(o.KeyFile)); len(entries) != 0 {
		t.Errorf("a key was made: %v", entries)
	}
}

// Some NAS disks accept a new mode but ignore it.
func TestReadableEncryptionKeyNeedsAttention(t *testing.T) {
	o := options(t.TempDir(), newClock())
	path := filepath.Join(o.ConfigDir, "encryption.key")
	i, s := launch(t, o)
	i.claim(t)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o666); err != nil {
		t.Fatal(err)
	}

	i = start(t, o)
	if !strings.Contains(i.log.String(), "mode 0666") {
		t.Errorf("the log doesn't explain the problem:\n%s", i.log)
	}
	if a := i.send(t, "GET", "/api/health", nil); a.status != 200 {
		t.Errorf("health = %+v, want the service to keep running", a)
	}
	i.send(t, "POST", "/api/session", body{"password": password})
	u, _ := i.follow(t)()
	if u.Status != "ok" || len(u.Attention) != 1 || !strings.Contains(u.Attention[0].Text, "mode 0666") {
		t.Errorf("update = %+v, want one item about the mode", u)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if u, _ := i.follow(t)(); len(u.Attention) != 0 {
		t.Errorf("attention after the mode was corrected = %+v", u.Attention)
	}
}
